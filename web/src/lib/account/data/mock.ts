import { ApiError } from '#lib/api/client.ts';
import { mockTasks } from '#lib/api/mock-tasks.ts';
import type { MyDataApi } from './types.ts';

/*
 * `api.myData` in `npm run dev:mock` and the tests, in memory. What the demo
 * does depends on the file or the passphrase the person gives, so every
 * screen and every refusal can be reached without a server:
 *
 *  - protected export: a passphrase that starts with "busy" is refused (503 `busy`);
 *  - archive import: a name with "broken" is not an archive (422 `import_invalid`),
 *    "quota" does not fit (422 `import_over_quota`), "again" finds an import running
 *    (409), "interrupted" ends cut by a stop; a name ending `.age` needs a
 *    passphrase, and "wrong" is not the right one; the others end well, with a summary;
 *  - a component's file: "bad" is not readable (400), "huge" is too big (413),
 *    "limit" is over the limits (422), "busy" meets an import (409), "simple"
 *    loses details; the others end well.
 */

export interface MockMyDataContext {
	delay(): Promise<void>;
	now(): number;
	/** The name of a file of the personal space, or undefined when it is not one. */
	nodeName(id: string): string | undefined;
}

const SUMMARY_FILES = {
	state: 'done',
	reason: '',
	added: 12,
	updated: 2,
	replaced: 1,
	unchanged: 30,
	folders: 3,
	trashed: 0,
	skipped: [{ name: 'files/../notes.txt', reason: 'unsafe_name' }],
	more: 0
};

function summary(mode: 'merge' | 'replace') {
	return {
		mode,
		cancelled: false,
		interrupted: false,
		unknown: false,
		files: { ...SUMMARY_FILES, trashed: mode === 'replace' ? 44 : 0 },
		addons: [
			{
				id: 'notes',
				state: 'imported',
				added: 42,
				updated: 1,
				unchanged: 3,
				skipped: [{ name: 'Brouillon', reason: 'empty' }],
				simplified: [{ name: 'Plan du jardin', lost: ['nested_folder'] }],
				more: 0
			},
			{
				id: 'calendar',
				state: 'error',
				reason: 'import_over_limit',
				error: {
					code: 'import_over_limit',
					message: 'over',
					unit: 'events',
					existing: 9990,
					adding: 20,
					limit: 10000
				},
				added: 0,
				updated: 0,
				unchanged: 0,
				skipped: [],
				simplified: [],
				more: 0
			},
			{
				id: 'reminders',
				state: 'not_added',
				added: 0,
				updated: 0,
				unchanged: 0,
				skipped: [],
				simplified: [],
				more: 0
			}
		]
	};
}

function interruptedSummary(mode: 'merge' | 'replace') {
	return {
		mode,
		cancelled: false,
		interrupted: true,
		unknown: false,
		files: { ...SUMMARY_FILES, state: 'partial', reason: 'interrupted', added: 5, skipped: [] },
		addons: [
			{
				id: 'notes',
				state: 'not_done',
				reason: 'interrupted',
				added: 0,
				updated: 0,
				unchanged: 0,
				skipped: [],
				simplified: [],
				more: 0
			}
		]
	};
}

export function createMockMyData(ctx: MockMyDataContext): MyDataApi {
	return {
		exportUrl: () => '/api/v1/account/export',
		async exportProtected(passphrase) {
			await ctx.delay();
			if (passphrase.startsWith('busy')) {
				throw new ApiError(503, 'busy', 'Another archive is being protected right now.', {
					retryAfter: 2
				});
			}
			return {
				blob: new Blob(['age-encryption.org/v1 (demo)'], {
					type: 'application/octet-stream'
				}),
				filename: 'orrby-alex-2026-12-04.zip.age'
			};
		},
		async importArchive({ node, mode, passphrase }) {
			await ctx.delay();
			const name = ctx.nodeName(node);
			if (name === undefined) throw new ApiError(404, 'not_found', 'No such file.');
			if (name.includes('again')) {
				throw new ApiError(409, 'import_running', 'An import is already running.');
			}
			if (name.endsWith('.age') && !passphrase) {
				throw new ApiError(422, 'passphrase_required', 'This archive is protected.');
			}
			if (name.endsWith('.age') && passphrase !== undefined && passphrase.includes('wrong')) {
				throw new ApiError(422, 'passphrase_wrong', 'Wrong passphrase.');
			}
			if (name.includes('broken')) {
				throw new ApiError(422, 'import_invalid', 'Not an archive.', {
					details: { reason: 'no_manifest' }
				});
			}
			if (name.includes('quota')) {
				throw new ApiError(422, 'import_over_quota', 'Does not fit.', {
					details: { need: 5_000_000_000, used: 8_000_000_000, limit: 10_000_000_000 }
				});
			}
			const now = ctx.now();
			const interrupted = name.includes('interrupted');
			return {
				task: mockTasks.add({
					kind: 'account.import',
					state: interrupted ? 'failed' : 'done',
					progress: interrupted ? 0.5 : 1,
					errorCode: interrupted ? 'import_interrupted' : null,
					createdAt: now - 4000,
					startedAt: now - 3000,
					finishedAt: now,
					input: { id: node, name, parentId: null, spaceId: 1 },
					output: null,
					result: interrupted ? interruptedSummary(mode) : summary(mode)
				})
			};
		},
		async importFile(addon, mode, file) {
			await ctx.delay();
			const name = file instanceof File ? file.name : '';
			if (name.includes('bad')) throw new ApiError(400, 'import_invalid', 'Not readable.');
			if (name.includes('huge')) throw new ApiError(413, 'import_too_large', 'Too large.');
			if (name.includes('busy')) throw new ApiError(409, 'import_running', 'Running.');
			if (name.includes('limit')) {
				throw new ApiError(422, 'import_over_limit', 'Over the limit.', {
					details: {
						unit:
							addon === 'notes'
								? 'notes'
								: addon === 'calendar'
									? 'events'
									: 'reminders',
						existing: 19_990,
						adding: 20,
						limit: 20_000
					}
				});
			}
			const simple = name.includes('simple');
			return {
				added: mode === 'replace' ? 40 : 42,
				updated: 1,
				unchanged: mode === 'replace' ? 0 : 3,
				skipped: [{ name: 'Sans titre', reason: 'empty' }],
				simplified: simple
					? [
							{ name: 'Dentiste', lost: ['alarm', 'attendees'] },
							{ name: 'Réunion', lost: ['repeat'] }
						]
					: [],
				more: simple ? 2 : 0
			};
		},
		async hasData(addon) {
			await ctx.delay();
			return addon === 'notes' ? true : addon === 'reminders' ? false : null;
		}
	};
}
