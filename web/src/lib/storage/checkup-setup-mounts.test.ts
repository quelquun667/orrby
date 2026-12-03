import { describe, expect, it } from 'vitest';
import { fileErrorMessage, nameMessage } from '#lib/files/errors.ts';
import { ApiError } from '#lib/api/client.ts';
import type { CheckFinding } from '#lib/api/types.ts';
import { MOCK_MOUNTS } from '#lib/api/mock.ts';
import { setupMountFindings } from '#lib/api/mock-mounts.ts';
import {
	checkupText,
	isMountFinding,
	mountAttention,
	mountFindingGroups,
	worstStatus
} from './checkup.ts';

/* The bilan of the wizard's folders: grouped by folder, in the words of the UI. */

const chosen = [
	{ path: '/mnt/photos', readOnly: true },
	{ path: '/mnt/private', readOnly: true },
	{ path: '/mnt/archive-usb', readOnly: true }
];

describe('the lines of the folders chosen in the wizard', () => {
	const findings = setupMountFindings(chosen, MOCK_MOUNTS);

	it('are all mount lines, grouped one group per folder in the order sent', () => {
		expect(findings.every(isMountFinding)).toBe(true);
		const groups = mountFindingGroups(
			findings,
			chosen.map((item) => item.path)
		);
		expect(groups.map((group) => group[0]?.params?.name)).toEqual([
			'photos',
			'private',
			'archive-usb'
		]);
	});

	it('find the folder by its name when the numbers do not add up', () => {
		const withoutPrivate = findings.filter((line) => line.params?.name !== 'private');
		const groups = mountFindingGroups(
			withoutPrivate,
			chosen.map((item) => item.path)
		);
		expect(groups[1]).toEqual([]);
		expect(groups[2]?.[0]?.params?.name).toBe('archive-usb');
	});

	it('say what to look at, worst first, and never the lines that went well', () => {
		const [photos, secret] = mountFindingGroups(
			findings,
			chosen.map((item) => item.path)
		);
		expect(worstStatus(photos ?? [])).toBe('warning');
		expect(worstStatus(secret ?? [])).toBe('problem');
		expect(mountAttention(secret ?? []).map((line) => line.id.split('.')[2])).toEqual([
			'readable',
			'writable',
			'indexed',
			'watch'
		]);
		expect(mountAttention(photos ?? []).every((line) => line.status !== 'ok')).toBe(true);
	});

	it('write the left-out items of a scan from an object, with no cast', () => {
		const indexed = findings.find(
			(line: CheckFinding) => line.id.endsWith('.indexed') && line.reason === 'skipped'
		)!;
		expect(indexed.params?.skipped).toEqual({ hidden: 212, symlink: 3 });
		const words = checkupText(indexed);
		expect(words.text).toContain('212');
		expect(words.text).toContain('3');
		expect(words.title).toContain('photos');
	});

	it('say a folder the server cannot read in the UI words', () => {
		const denied = findings.find((line) => line.reason === 'denied')!;
		expect(checkupText(denied).text).toContain('may not read');
	});
});

describe('the new error codes', () => {
	it('says a file that changed during the read', () => {
		const text = fileErrorMessage(new ApiError(409, 'file_changed', 'changed'));
		expect(text).toBe('This file changed while it was being read. Try again.');
	});

	it('says a hidden name in a space that does not show hidden files', () => {
		expect(nameMessage('hidden')).toContain('hidden files');
	});
});
