import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import type { CheckFinding, MountCheck, MountProblem, SkipReason } from '#lib/api/types.ts';
import {
	KNOWN_MOUNT_REASONS,
	MOUNT_UNCHECKED_REASONS,
	MOUNT_WARNING_REASONS,
	checkupText,
	textKeys
} from './checkup.ts';
import { mountSaveError } from './mount-errors.ts';
import {
	MOUNT_PROBLEMS,
	STATE_TEXT,
	WATCH_TEXT,
	WATCH_TODO,
	levelOf,
	mountNameCode,
	removalConfirmed,
	sameAccess,
	setLevel,
	sidebarStatus,
	skippedText,
	writeBlock
} from './mounts.ts';
import { ApiError } from '#lib/api/client.ts';

function load(locale: string): Record<string, unknown> {
	const url = new URL(`../../../messages/${locale}.json`, import.meta.url);
	return JSON.parse(readFileSync(url, 'utf8')) as Record<string, unknown>;
}
const LOCALES = { en: load('en'), fr: load('fr') };

describe('the names of a space', () => {
	it('starts empty: required, then 64 characters at most, then unique ignoring case', () => {
		expect(mountNameCode('', [])).toBe('required');
		expect(mountNameCode('   ', [])).toBe('required');
		expect(mountNameCode('x'.repeat(64), [])).toBeNull();
		expect(mountNameCode('x'.repeat(65), [])).toBe('too_long');
		expect(mountNameCode('Photos', ['photos'])).toBe('taken');
		expect(mountNameCode('Photos', ['Docs'])).toBeNull();
	});

	it('removal needs the exact name, and an empty box never matches', () => {
		expect(removalConfirmed('', '')).toBe(false);
		expect(removalConfirmed('', 'Photos')).toBe(false);
		expect(removalConfirmed(' Photos ', 'Photos')).toBe(true);
		expect(removalConfirmed('photos', 'Photos')).toBe(false);
	});
});

describe('who can change what', () => {
	const open = { readOnly: false, scan: { state: 'ready' as const, files: 1 } };
	it('blocks a read-only space and an offline one, with the reason', () => {
		expect(writeBlock(open, 'write')).toBeNull();
		expect(writeBlock({ ...open, readOnly: true }, 'full')).toBe('read_only');
		expect(writeBlock({ ...open, scan: { state: 'offline', files: 1 } }, 'full')).toBe(
			'offline'
		);
		expect(writeBlock(open, 'read')).toBe('no_right');
		// Offline wins: the folder is not there whatever the settings.
		expect(writeBlock({ readOnly: true, scan: { state: 'offline', files: 1 } }, 'full')).toBe(
			'offline'
		);
	});

	it('says in the sidebar what a mounted space is doing, and nothing for a calm one', () => {
		const base = { kind: 'mounted' as const, readOnly: false };
		expect(sidebarStatus({ ...base, scan: { state: 'ready', files: 5 } })).toBeNull();
		expect(sidebarStatus({ ...base, scan: { state: 'scanning', files: 5 } })?.kind).toBe(
			'scanning'
		);
		expect(sidebarStatus({ ...base, scan: { state: 'offline', files: 5 } })?.kind).toBe(
			'offline'
		);
		expect(sidebarStatus({ ...base, scan: { state: 'suspect_empty', files: 0 } })?.kind).toBe(
			'problem'
		);
		expect(
			sidebarStatus({ ...base, readOnly: true, scan: { state: 'ready', files: 5 } })?.kind
		).toBe('read_only');
		expect(sidebarStatus({ kind: 'shared', readOnly: false })).toBeNull();
	});

	it('keeps one entry per person and removes it on "no access"', () => {
		let access = setLevel([], 4, 'read');
		access = setLevel(access, 4, 'write');
		expect(access).toEqual([{ userId: 4, level: 'write' }]);
		expect(levelOf(access, 4)).toBe('write');
		expect(levelOf(access, 9)).toBe('none');
		expect(setLevel(access, 4, 'none')).toEqual([]);
		expect(
			sameAccess(
				[
					{ userId: 1, level: 'read' },
					{ userId: 2, level: 'write' }
				],
				[
					{ userId: 2, level: 'write' },
					{ userId: 1, level: 'read' }
				]
			)
		).toBe(true);
		expect(sameAccess([{ userId: 1, level: 'read' }], [{ userId: 1, level: 'write' }])).toBe(
			false
		);
	});

	it('writes what the scan left out as a sentence', () => {
		expect(skippedText({})).toBe('');
		expect(skippedText({ symlink: 2, hidden: 0, bad_name: 1 })).toMatch(/2 .+, 1 /);
	});
});

describe('the errors of a call', () => {
	it('says which field of a 422 is wrong, the confirmation, the network, and anything else', () => {
		const fields = (f: Record<string, string>) =>
			mountSaveError(new ApiError(422, 'validation', 'x', { fields: f as never }));
		expect(fields({ path: 'is_data' })).not.toBe(fields({ path: 'taken' }));
		expect(fields({ name: 'taken' })).not.toBe(fields({ name: 'too_long' }));
		expect(fields({ 'access.0.userId': 'invalid' })).toBeTruthy();
		expect(mountSaveError(new ApiError(409, 'mount_confirm', 'x'))).not.toBe(
			mountSaveError(new ApiError(500, 'internal', 'x'))
		);
		expect(mountSaveError(new ApiError(0, 'network', 'x'))).not.toBe(
			mountSaveError(new Error('x'))
		);
		expect(mountSaveError(new ApiError(404, 'not_found', 'x'))).not.toBe(
			mountSaveError(new ApiError(500, 'internal', 'x'))
		);
	});
});

describe.each(Object.entries(LOCALES))('texts of the mounted spaces in %s', (_locale, messages) => {
	const has = (key: string) => expect(messages, key).toHaveProperty(key);

	it('has a text and what to do for every folder problem', () => {
		const expected: MountProblem[] = [
			'bad_path',
			'missing',
			'not_dir',
			'not_under_mounts',
			'is_data',
			'contains_data',
			'inside_data',
			'denied',
			'unverified'
		];
		expect([...MOUNT_PROBLEMS].sort()).toEqual([...expected].sort());
		for (const problem of expected) {
			has(`mount_problem_${problem}`);
			has(`mount_problem_${problem}_todo`);
		}
	});

	it('has a text for every state, watch state and skip reason', () => {
		for (const state of Object.keys(STATE_TEXT)) has(`mount_state_${state}`);
		for (const watch of Object.keys(WATCH_TEXT)) has(`mount_watch_${watch}`);
		for (const watch of Object.keys(WATCH_TODO)) {
			if (WATCH_TODO[watch as keyof typeof WATCH_TODO]) has(`mount_watch_${watch}_todo`);
		}
		const skips: SkipReason[] = [
			'bad_name',
			'reserved',
			'hidden',
			'symlink',
			'special',
			'denied',
			'data_dir',
			'too_deep'
		];
		for (const reason of skips) has(`mount_skip_${reason}`);
	});

	it('has a title for every check of a space', () => {
		for (const check of Object.keys(KNOWN_MOUNT_REASONS)) has(`checkup_mount_${check}_title`);
	});

	it('has a text for every (check, reason) pair of the bilan, and what to do unless it is fine', () => {
		for (const [check, reasons] of Object.entries(KNOWN_MOUNT_REASONS)) {
			for (const reason of reasons) {
				const status: CheckFinding['status'] =
					reason === 'ok'
						? 'ok'
						: MOUNT_UNCHECKED_REASONS.has(reason)
							? 'unchecked'
							: MOUNT_WARNING_REASONS.has(reason)
								? 'warning'
								: 'problem';
				const finding: CheckFinding = {
					id: `mount.7.${check as MountCheck}`,
					status,
					reason: reason === 'ok' ? undefined : reason
				};
				const key = textKeys(finding).find((candidate) => candidate in messages);
				expect(key, `${check} ${reason}`).toBeDefined();
				expect(key, `${check} ${reason}`).not.toBe('checkup_unknown');
				expect(key, `${check} ${reason}`).not.toBe('checkup_skipped');
				if (status === 'problem' || status === 'warning') {
					expect(messages, `${key}_todo`).toHaveProperty(`${key}_todo`);
				}
			}
		}
	});

	it('has the generic "skipped" line for a check that did not run', () => {
		const key = textKeys({ id: 'mount.7.readable', status: 'unchecked', reason: 'skipped' });
		expect(key).toEqual(['checkup_skipped']);
		has('checkup_skipped');
	});

	it('has the banners, the dialogs and the errors of a mounted space', () => {
		for (const key of [
			'mount_banner_scanning_title',
			'mount_banner_offline_title',
			'mount_banner_empty_title',
			'mount_banner_read_only_title',
			'mount_trash_note',
			'err_space_offline',
			'err_mount_read_only_fs',
			'explorer_space_offline_title',
			'mount_remove_title',
			'mount_dialog_add_title'
		]) {
			has(key);
		}
	});
});

describe('the lines of a mounted space', () => {
	it('names the space in the title and fills the text with its numbers', () => {
		const text = checkupText({
			id: 'mount.7.indexed',
			status: 'ok',
			params: { spaceId: 7, name: 'Photos', files: 18432, dirs: 1300, bytes: 5 * 1024 ** 3 }
		});
		expect(text.title).toContain('Photos');
		expect(text.text).toContain('Photos');
		expect(text.text).not.toContain('{');
		expect(text.text).not.toContain('–');
	});

	it('tells the system limit when the watch is partial, with the sysctl', () => {
		const text = checkupText({
			id: 'mount.7.watch',
			status: 'warning',
			reason: 'partial',
			params: { spaceId: 7, name: 'Archive', watches: 8192, limit: 8192 }
		});
		expect(text.todo).toContain('max_user_watches');
	});

	it('writes the skipped items of the scan (an object in the params) as a sentence', () => {
		const text = checkupText({
			id: 'mount.7.indexed',
			status: 'warning',
			reason: 'skipped',
			params: {
				spaceId: 7,
				name: 'Photos',
				files: 100,
				skipped: { symlink: 2, bad_name: 1 }
			} as never
		});
		expect(text.text).not.toContain('[object');
		expect(text.text).toMatch(/2 /);
	});
});
