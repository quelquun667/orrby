import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { AdminMount, Mount } from '#lib/api/types.ts';
import {
	addCreate,
	applySteps,
	blockedSteps,
	clearAbout,
	countChanges,
	createKey,
	effectiveMount,
	emptyPending,
	markRemove,
	markRescan,
	planSteps,
	removeCreate,
	settle,
	setEdit,
	updateKey,
	validateEdit,
	validateNew,
	type NewMount
} from './mounts-pending.ts';

const mount = (id: number, name: string, patch: Partial<AdminMount> = {}): AdminMount => ({
	id,
	name,
	path: `/mnt/${name.toLowerCase()}`,
	readOnly: false,
	showHidden: false,
	access: [],
	scan: {
		state: 'ready',
		files: 10,
		dirs: 2,
		bytes: 1000,
		skipped: {},
		startedAt: null,
		finishedAt: null,
		watch: 'on'
	},
	...patch
});

const folders: Mount[] = [
	{ path: '/mnt/photos', name: 'photos', readOnlyFs: false, mountedSpaceId: 100 },
	{ path: '/mnt/media', name: 'media', readOnlyFs: false },
	{ path: '/mnt/usb', name: 'usb', readOnlyFs: true },
	{ path: '/mnt/data', name: 'data', readOnlyFs: false, problem: 'is_data' }
];
const stored = [mount(100, 'Photos'), mount(101, 'Docs', { path: '/mnt/docs' })];

const fresh = (patch: Partial<NewMount> = {}): NewMount => ({
	key: 'k1',
	path: '',
	name: '',
	readOnly: false,
	showHidden: false,
	access: [],
	...patch
});

describe('an empty form', () => {
	it('is not a change and cannot be added: a folder has to be chosen', () => {
		expect(countChanges(emptyPending())).toBe(0);
		expect(planSteps(stored, emptyPending())).toEqual([]);
		expect(validateNew(fresh(), stored, folders, emptyPending())).toEqual({ path: 'required' });
	});

	it('refuses a data folder, a folder already used and a folder that does not exist', () => {
		const check = (path: string) =>
			validateNew(fresh({ path }), stored, folders, emptyPending());
		expect(check('/mnt/data')).toEqual({ path: 'is_data' });
		expect(check('/mnt/photos')).toEqual({ path: 'taken' });
		expect(check('/mnt/nowhere')).toEqual({ path: 'missing' });
		expect(check('/mnt/media')).toEqual({});
	});

	it('takes the folder name when none is typed, and refuses a name already used', () => {
		expect(
			validateNew(
				fresh({ path: '/mnt/media', name: 'photos' }),
				stored,
				folders,
				emptyPending()
			)
		).toEqual({
			name: 'taken'
		});
		expect(
			validateNew(
				fresh({ path: '/mnt/media', name: 'x'.repeat(65) }),
				stored,
				folders,
				emptyPending()
			)
		).toEqual({
			name: 'too_long'
		});
		// "photos" is the folder name of a space called "Photos": the default name collides too.
		expect(
			validateNew(
				fresh({ path: '/mnt/old/photos' }),
				stored,
				[...folders, { path: '/mnt/old/photos', name: 'photos', readOnlyFs: false }],
				emptyPending()
			)
		).toEqual({
			name: 'taken'
		});
	});

	it('does not let two pending additions take the same folder or name', () => {
		const p = addCreate(emptyPending(), fresh({ key: 'a', path: '/mnt/media' }));
		expect(validateNew(fresh({ key: 'b', path: '/mnt/media' }), stored, folders, p)).toEqual({
			path: 'taken'
		});
		// Editing the first one against itself is fine.
		expect(validateNew(fresh({ key: 'a', path: '/mnt/media' }), stored, folders, p)).toEqual(
			{}
		);
	});

	it('frees the folder and the name of a space that is pending removal', () => {
		const p = markRemove(emptyPending(), 100, 'Photos');
		expect(
			validateNew(fresh({ path: '/mnt/photos', name: 'Photos' }), stored, folders, p)
		).toEqual({});
	});
});

describe('changes to a stored space', () => {
	it('count one per space, and a value put back is no change', () => {
		let p = setEdit(emptyPending(), stored[0], { name: 'Pictures', showHidden: true });
		expect(countChanges(p)).toBe(1);
		expect(p.edits[100]).toEqual({ name: 'Pictures', showHidden: true });
		p = setEdit(p, stored[0], { name: 'Photos', showHidden: false });
		expect(p.edits[100]).toBeUndefined();
		expect(countChanges(p)).toBe(0);
	});

	it('shows the space as it will be once saved', () => {
		const p = setEdit(emptyPending(), stored[0], { readOnly: true });
		expect(effectiveMount(stored[0], p).readOnly).toBe(true);
		expect(stored[0].readOnly).toBe(false);
	});

	it('makes the people of a space that becomes read-only read-only too', () => {
		const space = mount(5, 'Shared', { access: [{ userId: 2, level: 'write' }] });
		const p = setEdit(emptyPending(), space, { readOnly: true });
		expect(p.edits[5].access).toEqual([{ userId: 2, level: 'read' }]);
	});

	it('refuses a new name already used by another space, as they will be', () => {
		expect(validateEdit(stored[0], 'Docs', stored, emptyPending())).toBe('taken');
		expect(validateEdit(stored[0], 'photos', stored, emptyPending())).toBeNull();
		expect(validateEdit(stored[0], '  ', stored, emptyPending())).toBe('required');
		const renamed = setEdit(emptyPending(), stored[1], { name: 'Archive' });
		expect(validateEdit(stored[0], 'Archive', stored, renamed)).toBe('taken');
		expect(validateEdit(stored[0], 'Docs', stored, renamed)).toBeNull();
	});

	it('is dropped with the space it marks for removal, and a removal can be undone', () => {
		let p = setEdit(emptyPending(), stored[0], { showHidden: true });
		p = markRescan(p, 100, false);
		p = markRemove(p, 100, 'Photos');
		expect(p.edits[100]).toBeUndefined();
		expect(p.rescans[100]).toBeUndefined();
		expect(countChanges(p)).toBe(1);
		expect(countChanges(clearAbout(p, 100))).toBe(0);
		// A removed space cannot be scanned again.
		expect(markRescan(p, 100, true).rescans[100]).toBeUndefined();
	});
});

describe('Save', () => {
	it('removes first, then changes, then scans, then adds', () => {
		let p = emptyPending();
		p = addCreate(p, fresh({ key: 'n', path: '/mnt/media', name: 'Media' }));
		p = markRescan(p, 101, true);
		p = setEdit(p, stored[0], { showHidden: true });
		p = markRemove(p, 101, 'Docs');
		const steps = planSteps(stored, p);
		expect(steps.map((s) => s.key)).toEqual(['remove:101', 'update:100', createKey('n')]);
		expect(planSteps(stored, markRescan(emptyPending(), 100, true)).map((s) => s.key)).toEqual([
			'rescan:100'
		]);
	});

	it('sends the request of an addition with the read-only rule applied', () => {
		const p = addCreate(
			emptyPending(),
			fresh({
				path: '/mnt/usb',
				name: ' USB ',
				readOnly: true,
				access: [{ userId: 3, level: 'write' }]
			})
		);
		const [step] = planSteps(stored, p);
		expect(step).toMatchObject({
			kind: 'create',
			body: {
				path: '/mnt/usb',
				name: 'USB',
				readOnly: true,
				access: [{ userId: 3, level: 'read' }]
			}
		});
	});

	it('does not send what the browser knows the server would refuse', () => {
		let p = addCreate(emptyPending(), fresh({ key: 'a', path: '/mnt/data' }));
		p = setEdit(p, stored[0], { name: 'Docs' });
		const blocked = blockedSteps(stored, folders, p);
		expect(blocked[createKey('a')]).toEqual({ path: 'is_data' });
		expect(blocked[updateKey(100)]).toEqual({ name: 'taken' });
	});

	it('keeps what failed pending and goes on with the others', async () => {
		let p = emptyPending();
		p = setEdit(p, stored[0], { showHidden: true });
		p = markRescan(p, 100, false);
		p = addCreate(p, fresh({ key: 'n', path: '/mnt/media' }));
		const steps = planSteps(stored, p);
		const result = await applySteps(steps, async (step) => {
			if (step.key === 'update:100') throw new ApiError(422, 'validation', 'bad');
		});
		// The rescan of the same space is not sent after its update failed.
		expect(result.done).toEqual([createKey('n')]);
		expect(result.failed.map((f) => f.key)).toEqual(['update:100']);
		const left = settle(p, result.done);
		expect(left.creates).toEqual([]);
		expect(left.edits[100]).toBeDefined();
		expect(left.rescans[100]).toBeDefined();
		expect(countChanges(left)).toBe(2);
	});

	it('stops at once when the session is over', async () => {
		const p = removeCreate(
			addCreate(
				addCreate(emptyPending(), fresh({ key: 'a', path: '/mnt/media' })),
				fresh({ key: 'b', path: '/mnt/usb' })
			),
			'zz'
		);
		let calls = 0;
		const result = await applySteps(
			planSteps(stored, p),
			async () => {
				calls++;
				throw new ApiError(401, 'unauthenticated', 'no');
			},
			(error) => error instanceof ApiError && error.status === 401
		);
		expect(calls).toBe(1);
		expect(result.failed).toHaveLength(1);
	});
});
