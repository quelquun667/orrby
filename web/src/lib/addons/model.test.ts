import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { AdminAddon } from '#lib/api/types.ts';
import {
	buildRequest,
	canErase,
	cancelChoice,
	cardStatus,
	confirmMatches,
	countChanges,
	dropSettings,
	idleMemory,
	droppedErases,
	emptyPending,
	fromOf,
	invalidSettings,
	isAdded,
	noSettings,
	saveFailure,
	setRemove,
	setSettings,
	settingsFailure,
	settingsToSend,
	settle,
	shouldPollTools,
	split,
	toggleAdd,
	type SettingsChange
} from './model.ts';

/** The addedAt of every card with a row in these tests. */
const AT = '2026-11-15T10:00:00Z';

function addon(
	id: string,
	state: AdminAddon['state'],
	extra: Partial<AdminAddon> = {}
): AdminAddon {
	return {
		id,
		nameKey: `addon_${id}_name`,
		descriptionKey: `addon_${id}_description`,
		version: '0.2.0',
		state,
		lastError: state === 'error' ? 'it broke' : null,
		idleCost: { memoryBytes: 1024, tasks: 0 },
		needsTools: false,
		addedAt: state === null ? null : AT,
		audience: 'people',
		access: { everyone: true, users: [], groups: [], people: 1 },
		...extra
	};
}

const notes = addon('notes', 'added');
const video = addon('videopreviews', null, { needsTools: true });
const old = addon('old', 'removed');

describe('what is pending', () => {
	it('starts empty: nothing is sent, nothing is counted', () => {
		expect(countChanges(emptyPending)).toBe(0);
		expect(buildRequest(emptyPending)).toEqual({ changes: [] });
	});

	it('marks an add, and undoes it by marking again', () => {
		const one = toggleAdd(emptyPending, video);
		expect(one).toEqual({ videopreviews: { action: 'add' } });
		expect(cardStatus(video, one)).toBe('will_add');
		expect(toggleAdd(one, video)).toEqual({});
	});

	it('cannot add what is already added, in any of its added states', () => {
		for (const state of ['added', 'error', 'waiting_tools'] as const) {
			expect(toggleAdd(emptyPending, addon('x', state))).toBe(emptyPending);
		}
	});

	it('adds back a removed component, which keeps its data', () => {
		expect(isAdded(old)).toBe(false);
		expect(toggleAdd(emptyPending, old)).toEqual({ old: { action: 'add' } });
	});

	it('keeps the data by default and says nothing about a name', () => {
		const next = setRemove(emptyPending, notes, 'keep');
		expect(next).toEqual({ notes: { action: 'remove', data: 'keep' } });
		expect(cardStatus(notes, next)).toBe('will_remove');
	});

	it('removes nothing that is not added', () => {
		expect(setRemove(emptyPending, video, 'keep')).toBe(emptyPending);
		expect(setRemove(emptyPending, old, 'keep')).toBe(emptyPending);
	});

	it('erases only when the typed identifier is exactly the id', () => {
		for (const typed of ['', 'Notes', ' notes', 'notes ', 'note', 'notes\n', 'Aperçus']) {
			expect(setRemove(emptyPending, notes, 'erase', typed), JSON.stringify(typed)).toBe(
				emptyPending
			);
			expect(confirmMatches('notes', typed)).toBe(false);
		}
		const next = setRemove(emptyPending, notes, 'erase', 'notes');
		expect(next).toEqual({
			notes: {
				action: 'remove',
				data: 'erase',
				confirmName: 'notes',
				from: 'added',
				addedAt: AT
			}
		});
		expect(cardStatus(notes, next)).toBe('will_erase');
	});

	it('a later choice replaces the earlier one, and undo drops it', () => {
		const erase = setRemove(emptyPending, notes, 'erase', 'notes');
		const keep = setRemove(erase, notes, 'keep');
		expect(keep).toEqual({ notes: { action: 'remove', data: 'keep' } });
		expect(cancelChoice(keep, 'notes')).toEqual({});
		expect(cardStatus(notes, cancelChoice(keep, 'notes'))).toBe('running');
	});

	it('shows each stored state on its card', () => {
		expect(cardStatus(addon('a', 'error'), emptyPending)).toBe('error');
		expect(cardStatus(addon('a', 'waiting_tools'), emptyPending)).toBe('waiting_tools');
		expect(cardStatus(old, emptyPending)).toBe('removed');
		expect(cardStatus(video, emptyPending)).toBe('available');
	});

	it('lists the added states under Added, the others under Available', () => {
		const parts = split([notes, addon('e', 'error'), addon('w', 'waiting_tools'), video, old]);
		expect(parts.added.map((a) => a.id)).toEqual(['notes', 'e', 'w']);
		expect(parts.available.map((a) => a.id)).toEqual(['videopreviews', 'old']);
	});
});

describe('the request', () => {
	it('sends every change in one request, adds first then removals, each by id', () => {
		let pending = setRemove(emptyPending, notes, 'erase', 'notes');
		pending = toggleAdd(pending, video);
		pending = setRemove(pending, addon('calendar', 'added'), 'keep');
		pending = toggleAdd(pending, old);
		expect(buildRequest(pending)).toEqual({
			changes: [
				{ id: 'old', action: 'add' },
				{ id: 'videopreviews', action: 'add' },
				{ id: 'calendar', action: 'remove', data: 'keep' },
				{
					id: 'notes',
					action: 'remove',
					data: 'erase',
					confirmName: 'notes',
					from: 'added',
					addedAt: AT
				}
			]
		});
	});

	it('puts data and confirmName only where the contract allows them', () => {
		const { changes } = buildRequest({
			a: { action: 'add' },
			b: { action: 'remove', data: 'keep' },
			c: { action: 'remove', data: 'erase', confirmName: 'c', from: 'removed', addedAt: AT }
		});
		expect(changes[0]).toEqual({ id: 'a', action: 'add' });
		expect('data' in changes[0] || 'confirmName' in changes[0]).toBe(false);
		expect('confirmName' in changes[1]).toBe(false);
		expect(changes[2].confirmName).toBe(changes[2].id);
	});
});

describe('after a save that stopped half way', () => {
	it('forgets what is done and keeps what is left', () => {
		const pending = {
			notes: { action: 'remove', data: 'keep' },
			videopreviews: { action: 'add' },
			gone: { action: 'add' }
		} as const;
		// notes was removed, videopreviews was not added, gone is no longer listed.
		const after = settle(pending, [addon('notes', 'removed'), video]);
		expect(after).toEqual({ videopreviews: { action: 'add' } });
	});

	it('keeps a removal of a component that is still added', () => {
		const pending = { notes: { action: 'remove', data: 'keep' } } as const;
		expect(settle(pending, [notes])).toEqual(pending);
	});
});

describe('how a failed save reads', () => {
	const fail = (status: number, code: string, message = 'x') =>
		saveFailure(new ApiError(status, code as never, message));

	it('tells busy, mismatch, not found and bad request apart', () => {
		expect(fail(409, 'addon_busy')).toEqual({ kind: 'busy' });
		expect(fail(422, 'addon_confirm_mismatch')).toEqual({ kind: 'mismatch' });
		expect(fail(404, 'addon_not_found')).toEqual({ kind: 'not_found' });
		expect(fail(400, 'bad_request')).toEqual({ kind: 'bad_request' });
		expect(fail(0, 'network')).toEqual({ kind: 'network' });
		expect(fail(401, 'unauthenticated')).toEqual({ kind: 'session' });
	});

	it('tells a confirmation given up apart (an erase asks one)', () => {
		expect(fail(0, 'cancelled')).toEqual({ kind: 'cancelled' });
	});

	it('keeps the words of a 500 as the server wrote them', () => {
		const message =
			'The change stopped at "add videopreviews", which failed. Done before it: nothing.';
		expect(fail(500, 'internal', message)).toEqual({ kind: 'server', message });
	});

	it('does not invent a message for a 500 without one, nor for a stranger error', () => {
		expect(fail(500, 'internal', '  ')).toEqual({ kind: 'other' });
		expect(saveFailure(new TypeError('boom'))).toEqual({ kind: 'other' });
	});
});

describe('erasing a component removed with its data kept (#173)', () => {
	it('offers the erase on a removed card only', () => {
		expect(canErase(old)).toBe(true);
		// Never added (or erased): nothing to erase. Added: the removal dialog erases.
		for (const other of [video, notes, addon('x', 'error'), addon('y', 'waiting_tools')]) {
			expect(canErase(other), other.state ?? 'null').toBe(false);
		}
	});

	it('marks the erase only with the exact id, and never a keep', () => {
		for (const typed of ['', 'Old', 'old ', 'notes']) {
			expect(setRemove(emptyPending, old, 'erase', typed), JSON.stringify(typed)).toBe(
				emptyPending
			);
		}
		expect(setRemove(emptyPending, old, 'keep')).toBe(emptyPending);
		const next = setRemove(emptyPending, old, 'erase', 'old');
		expect(next).toEqual({
			old: {
				action: 'remove',
				data: 'erase',
				confirmName: 'old',
				from: 'removed',
				addedAt: AT
			}
		});
		expect(cardStatus(old, next)).toBe('will_erase');
		expect(split([old]).available).toEqual([old]);
		expect(buildRequest(next)).toEqual({
			changes: [
				{
					id: 'old',
					action: 'remove',
					data: 'erase',
					confirmName: 'old',
					from: 'removed',
					addedAt: AT
				}
			]
		});
	});

	it('never marks an erase for a component never added', () => {
		expect(setRemove(emptyPending, video, 'erase', 'videopreviews')).toBe(emptyPending);
	});

	it('after a save that stopped half way, an erase is done only once nothing is left', () => {
		const pending = {
			old: {
				action: 'remove',
				data: 'erase',
				confirmName: 'old',
				from: 'removed',
				addedAt: AT
			},
			notes: {
				action: 'remove',
				data: 'erase',
				confirmName: 'notes',
				from: 'added',
				addedAt: AT
			}
		} as const;
		// old is erased; notes ended up removed with its data still there: its erase is still to do.
		expect(settle(pending, [addon('old', null), addon('notes', 'removed')])).toEqual({
			notes: { ...pending.notes, from: 'removed' }
		});
	});

	it('reads 409 addon_unknown_tables apart', () => {
		expect(saveFailure(new ApiError(409, 'addon_unknown_tables', 'x'))).toEqual({
			kind: 'unknown_tables'
		});
	});

	it('reads 409 addon_no_data apart', () => {
		expect(saveFailure(new ApiError(409, 'addon_no_data', 'x'))).toEqual({
			kind: 'no_data',
			names: []
		});
	});

	it('an erase keeps the state of its card when chosen: added (in error, waiting) or removed', () => {
		expect(fromOf(old)).toBe('removed');
		expect(fromOf(video)).toBe('removed');
		for (const state of ['added', 'error', 'waiting_tools'] as const) {
			expect(fromOf(addon('x', state))).toBe('added');
		}
		const erase = setRemove(emptyPending, addon('x', 'error'), 'erase', 'x');
		expect(buildRequest(erase).changes[0].from).toBe('added');
	});

	it('reads 409 addon_changed apart, and drops the erase of a removed card added again since', () => {
		expect(saveFailure(new ApiError(409, 'addon_changed', 'x'))).toEqual({
			kind: 'changed',
			names: []
		});
		const pending = {
			old: {
				action: 'remove',
				data: 'erase',
				confirmName: 'old',
				from: 'removed',
				addedAt: AT
			},
			notes: {
				action: 'remove',
				data: 'erase',
				confirmName: 'notes',
				from: 'removed',
				addedAt: AT
			},
			cal: {
				action: 'remove',
				data: 'erase',
				confirmName: 'cal',
				from: 'removed',
				addedAt: AT
			},
			video: { action: 'add' }
		} as const;
		const list = [
			addon('old', 'added'),
			addon('notes', 'error'),
			addon('cal', 'removed'),
			addon('video', null)
		];
		// old and notes were added again: their erase would delete what was added since.
		expect(settle(pending, list)).toEqual({ cal: pending.cal, video: pending.video });
		expect(droppedErases(pending, list)).toEqual({
			erased: [],
			addedAgain: [list[0], list[1]]
		});
		// Erased meanwhile: dropped as done, named apart.
		expect(droppedErases(pending, [addon('old', null)]).erased).toEqual([addon('old', null)]);
		// An erase chosen on an added card stays while the card is added.
		const added = { notes: { ...pending.notes, from: 'added' } } as const;
		expect(settle(added, [addon('notes', 'added')])).toEqual(added);
	});

	it('an erase keeps the addedAt of its card, and drops once the card was added again since', () => {
		// A card without row (only data left) has none: the request says none.
		const bare = addon('bare', 'removed', { addedAt: null });
		const none = setRemove(emptyPending, bare, 'erase', 'bare');
		expect(none.bare).toMatchObject({ from: 'removed', addedAt: null });
		expect('addedAt' in buildRequest(none).changes[0]).toBe(false);
		const pending = setRemove(emptyPending, old, 'erase', 'old');
		expect(buildRequest(pending).changes[0].addedAt).toBe(AT);
		// Added, filled and removed again: the same state, another addedAt.
		const again = addon('old', 'removed', { addedAt: '2026-11-18T08:00:00Z' });
		expect(settle(pending, [again])).toEqual({});
		expect(droppedErases(pending, [again])).toEqual({ erased: [], addedAgain: [again] });
		// A card without row that got one since is dropped too.
		const rowNow = addon('bare', 'removed');
		expect(settle(none, [rowNow])).toEqual({});
		// Still the card seen: kept.
		expect(settle(pending, [old])).toEqual(pending);
		expect(settle(none, [bare])).toEqual(none);
	});
});

describe('the settings of a component, pending like an add or a remove', () => {
	const ok: SettingsChange = { body: { retentionDays: 45, unquotedMaxBytes: null }, errors: {} };
	const bad: SettingsChange = {
		body: null,
		errors: { retentionDays: 'addon_history_settings_retention_range' }
	};

	it('keeps a change per component, and drops it when the draft is back to what is stored', () => {
		const one = setSettings(noSettings, 'history', ok);
		expect(settingsToSend(one)).toEqual(['history']);
		expect(setSettings(one, 'history', null)).toEqual({});
		// Nothing to drop: the same object, so nothing is told again.
		expect(setSettings(noSettings, 'history', null)).toBe(noSettings);
		expect(dropSettings(noSettings, 'history')).toBe(noSettings);
		expect(dropSettings(one, 'history')).toEqual({});
	});

	it('sends them in order of id, and names the drafts not valid', () => {
		let all = setSettings(noSettings, 'zeta', ok);
		all = setSettings(all, 'alpha', bad);
		expect(settingsToSend(all)).toEqual(['alpha', 'zeta']);
		expect(invalidSettings(all)).toEqual(['alpha']);
	});

	it('marks the running card modified, never another state', () => {
		const running = addon('history', 'added');
		const one = setSettings(noSettings, 'history', ok);
		expect(cardStatus(running, emptyPending, noSettings)).toBe('running');
		expect(cardStatus(running, emptyPending, one)).toBe('will_configure');
		// A removal chosen wins: the card shows it, and the page drops the settings.
		const removing = setRemove(emptyPending, running, 'keep');
		expect(cardStatus(running, removing, one)).toBe('will_remove');
		expect(cardStatus(addon('history', 'error'), emptyPending, one)).toBe('error');
	});

	it('reads a refusal of the settings', () => {
		const fields = { retentionDays: 'addon_history_settings_retention_range' } as const;
		expect(settingsFailure(new ApiError(401, 'unauthenticated', 'x'))).toEqual({
			kind: 'session'
		});
		expect(settingsFailure(new ApiError(422, 'validation', 'x', { fields }))).toEqual({
			kind: 'fields',
			fields
		});
		for (const code of [
			'addon_not_found',
			'addon_not_added',
			'addon_not_configurable'
		] as const) {
			expect(settingsFailure(new ApiError(409, code, 'x'))).toEqual({ kind: 'gone' });
		}
		expect(settingsFailure(new ApiError(0, 'network', 'x'))).toEqual({ kind: 'network' });
		expect(settingsFailure(new ApiError(500, 'unknown', 'x'))).toEqual({ kind: 'other' });
		expect(settingsFailure(new Error('x'))).toEqual({ kind: 'other' });
	});
});

describe('the memory a card states', () => {
	it('is the declared figure, and null when the component declares none (0 is not measured)', () => {
		expect(idleMemory({ memoryBytes: 3 * 1024 * 1024 })).toBe(3 * 1024 * 1024);
		expect(idleMemory({ memoryBytes: 0 })).toBeNull();
	});
});

describe('reading the list again while the Tools service is checked (#344)', () => {
	it('reads again only while the server says it is checking, and fewer than max times', () => {
		expect(shouldPollTools(null, 0)).toBe(false);
		expect(shouldPollTools({ toolsChecking: false }, 0)).toBe(false);
		expect(shouldPollTools({ toolsChecking: true }, 0)).toBe(true);
		expect(shouldPollTools({ toolsChecking: true }, 2, 3)).toBe(true);
		expect(shouldPollTools({ toolsChecking: true }, 3, 3)).toBe(false);
	});
});
