import { describe, expect, it } from 'vitest';
import type { ShareLink, User } from '#lib/api/types.ts';
import {
	countChanges,
	emptyPending,
	planSteps,
	setLinkCreation,
	setLinkPermission,
	settle,
	toggleDelete
} from '#lib/forms/users-pending.ts';
import {
	createRequest,
	emptyForm,
	endOfDay,
	formFromLink,
	updateRequest,
	validateForm
} from './options.ts';
import { previewPermission } from './permission.ts';
import { previewKindOf } from './public.ts';

const NOW = new Date(2026, 10, 22, 12, 0, 0);

const link = (over: Partial<ShareLink> = {}): ShareLink => ({
	id: 1,
	kind: 'share',
	state: 'active',
	item: null,
	createdBy: { id: 1, username: 'alex' },
	createdAt: '',
	expiresAt: null,
	disabledAt: null,
	hasPassword: false,
	maxDownloads: null,
	downloads: 0,
	maxFiles: null,
	maxFileBytes: null,
	filesReceived: 0,
	lastReceivedAt: null,
	optionsLocked: false,
	...over
});

const user = (id: number, setting?: 'allowed' | 'forbidden'): User => ({
	id,
	username: `u${id}`,
	isAdmin: false,
	source: 'local',
	disabled: false,
	quotaBytes: null,
	usedBytes: 0,
	createdAt: '',
	lastLoginAt: null,
	...(setting
		? { linkPermission: { setting, effective: setting === 'allowed', source: 'own' } }
		: {})
});

describe('the options of a link', () => {
	it('defaults to 7 days, with no password and no limit', () => {
		const request = createRequest(emptyForm(), 'n1', NOW);
		expect(request).toMatchObject({
			kind: 'share',
			nodeId: 'n1',
			password: null,
			maxDownloads: null
		});
		expect(new Date(request.expiresAt!).getTime() - NOW.getTime()).toBe(7 * 24 * 3600 * 1000);
	});

	it('"never" sends null, a date ends at the end of that day', () => {
		const never = { ...emptyForm(), expiry: 'never' as const };
		expect(createRequest(never, 'n', NOW).expiresAt).toBeNull();
		const date = { ...emptyForm(), expiry: 'date' as const, date: '2026-12-24' };
		expect(new Date(createRequest(date, 'n', NOW).expiresAt!).getDate()).toBe(24);
		expect(endOfDay('2026-02-31')).toBeNull();
	});

	it('refuses what the contract refuses', () => {
		const form = {
			...emptyForm(),
			expiry: 'date' as const,
			date: '2026-11-01',
			passwordOn: true,
			password: 'abc',
			limitDownloads: true,
			downloads: '0'
		};
		expect(validateForm(form, NOW)).toEqual({
			expiresAt: 'invalid',
			password: 'too_short',
			maxDownloads: 'invalid'
		});
		expect(validateForm({ ...form, expiry: 'date', date: '2060-01-01' }, NOW).expiresAt).toBe(
			'too_long'
		);
		expect(validateForm({ ...form, expiry: 'date', date: '' }, NOW).expiresAt).toBe('required');
	});

	it('a drop link has its own limits, in bytes', () => {
		const form = {
			...emptyForm('drop'),
			limitFiles: true,
			files: '3',
			limitSize: true,
			sizeMib: '0,5'
		};
		expect(createRequest(form, 'f', NOW)).toMatchObject({
			kind: 'drop',
			maxFiles: 3,
			maxFileBytes: 524288,
			maxDownloads: null
		});
	});

	it('an edit sends only what changed', () => {
		const current = link({
			hasPassword: true,
			maxDownloads: 5,
			expiresAt: '2030-01-01T10:00:00Z'
		});
		const form = formFromLink(current);
		expect(updateRequest(form, current, NOW)).toEqual({});
		expect(updateRequest({ ...form, password: 'new-secret' }, current, NOW)).toEqual({
			password: 'new-secret'
		});
		expect(updateRequest({ ...form, passwordOn: false }, current, NOW)).toEqual({
			password: null
		});
		expect(updateRequest({ ...form, expiry: 'never' }, current, NOW)).toEqual({
			expiresAt: null
		});
		expect(updateRequest({ ...form, limitDownloads: false }, current, NOW)).toEqual({
			maxDownloads: null
		});
	});

	it('an empty password field keeps the one a link has; a new link needs one', () => {
		const form = { ...emptyForm(), passwordOn: true, password: '' };
		expect(validateForm(form, NOW, { editing: true, hadPassword: true })).toEqual({});
		expect(validateForm(form, NOW).password).toBe('required');
	});
});

describe('the permission "Create links" on the Users page', () => {
	it('follows the order of the server: administrator, own setting, default', () => {
		expect(previewPermission(true, 'forbidden', 'allowed_only')).toMatchObject({
			effective: true,
			source: 'admin'
		});
		expect(previewPermission(false, 'allowed', 'allowed_only')).toMatchObject({
			effective: true,
			source: 'own'
		});
		expect(previewPermission(false, 'default', 'allowed_only')).toMatchObject({
			effective: false,
			source: 'default'
		});
		expect(previewPermission(false, 'default', 'everyone')).toMatchObject({
			effective: true,
			source: 'default'
		});
	});

	it('is a pending change that Save sends and settles, and that undoing removes', () => {
		let p = setLinkPermission(emptyPending(), user(2), 'forbidden');
		p = setLinkCreation(p, 'allowed_only', 'everyone');
		expect(countChanges(p)).toBe(2);
		const steps = planSteps([user(2)], p);
		expect(steps.map((s) => s.kind)).toEqual(['settings', 'update']);
		expect(steps[1]).toMatchObject({ userId: 2, body: { linkPermission: 'forbidden' } });
		expect(
			countChanges(
				settle(
					p,
					steps,
					steps.map((s) => s.key)
				)
			)
		).toBe(0);
		// Back to the stored value: nothing to save.
		expect(countChanges(setLinkPermission(p, user(2), 'default'))).toBe(1);
		expect(countChanges(setLinkCreation(p, 'everyone', 'everyone'))).toBe(1);
		expect(countChanges(setLinkPermission(emptyPending(), user(3, 'allowed'), 'allowed'))).toBe(
			0
		);
	});

	it('deleting an account drops its pending setting', () => {
		const p = toggleDelete(setLinkPermission(emptyPending(), user(2), 'forbidden'), 2);
		expect(planSteps([user(2)], p).map((s) => s.kind)).toEqual(['delete']);
	});
});

describe('what a visitor can preview', () => {
	it('shows pictures, sounds, videos and short text; offers the download for the rest', () => {
		expect(previewKindOf('image/jpeg', 'a.jpg', 10)).toBe('image');
		expect(previewKindOf('video/mp4', 'a.mp4', 10)).toBe('video');
		expect(previewKindOf('audio/mpeg', 'a.mp3', 10)).toBe('audio');
		expect(previewKindOf('text/plain', 'a.txt', 10)).toBe('text');
		expect(previewKindOf('text/plain', 'a.txt', 5 * 1024 * 1024)).toBe('none');
		expect(previewKindOf('application/pdf', 'a.pdf', 10)).toBe('none');
	});

	it("never puts an SVG or an HTML page in the visitor's page", () => {
		expect(previewKindOf('image/svg+xml', 'logo.svg', 10)).toBe('none');
		expect(previewKindOf('application/octet-stream', 'logo.SVG', 10)).toBe('none');
		expect(previewKindOf('text/html', 'page.html', 10)).toBe('none');
	});
});
