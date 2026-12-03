import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { ShareLink } from '#lib/api/types.ts';
import { explorer } from '#lib/files/explorer.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { sharing } from '#lib/sharing/state.svelte.ts';
import OpenerHost from '#lib/test/OpenerHost.svelte';
import ShareDialog from './ShareDialog.svelte';

/*
 * The Share dialog: the request it sends, the address it shows, and the
 * refusals it tells in words. Focus, Tab, Escape and the focus given back are
 * in the checklist of every dialog (app/dialogs.dom.test.ts).
 */

const link = (over: Partial<ShareLink> = {}): ShareLink => ({
	id: 9,
	kind: 'share',
	state: 'active',
	item: null,
	createdBy: { id: 1, username: 'alex' },
	createdAt: '2026-11-22T10:00:00Z',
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

let mounted: object[] = [];

beforeEach(() => {
	vi.spyOn(explorer, 'reload').mockResolvedValue();
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	sharing.dialog = null;
	sharing.changes = 0;
	sharing.disableRequest = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function open(dialog: NonNullable<typeof sharing.dialog>) {
	mounted.push(
		mount(ShareDialog, { target: document.body }),
		mount(OpenerHost as Component<{ onopen: () => void }>, {
			target: document.body,
			props: { onopen: () => (sharing.dialog = dialog) }
		})
	);
	const opener = document.getElementById('opener') as HTMLButtonElement;
	opener.focus();
	opener.click();
	await settle();
}

const folder = { mode: 'create', item: { id: 'f1', name: 'Projects', isDir: true } } as const;
const file = { mode: 'create', item: { id: 'e1', name: 'report.pdf', isDir: false } } as const;

const byId = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;
const form = () => document.querySelector('form')!;
const text = () => document.querySelector('[role="dialog"]')?.textContent ?? '';

async function check(id: string, on = true) {
	const box = byId<HTMLInputElement>(id);
	box.checked = on;
	box.dispatchEvent(new Event('change', { bubbles: true }));
	await settle();
}

async function type(id: string, value: string) {
	const field = byId<HTMLInputElement>(id);
	field.value = value;
	field.dispatchEvent(new Event('input', { bubbles: true }));
	await settle();
}

const submit = async () => {
	form().dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
	await settle();
};

describe('the form', () => {
	it('offers no choice of kind for a file', async () => {
		await open(file);
		expect(document.querySelector('input[name="share-kind"]')).toBeNull();
	});

	it('offers the drop for a folder', async () => {
		await open(folder);
		expect(document.querySelectorAll('input[name="share-kind"]')).toHaveLength(2);
	});

	it('Enter in a field validates: the form has one submit button and nothing else submits', async () => {
		await open(folder);
		const buttons = [...form().querySelectorAll('button')];
		expect(buttons.filter((button) => button.type === 'submit')).toHaveLength(1);
	});

	it('sends the options as typed and then shows the address to copy', async () => {
		const create = vi
			.spyOn(api, 'createLink')
			.mockResolvedValue({ link: link(), url: 'https://orrby.example/s/abc' });
		await open(file);
		await check('share-password-on');
		await type('share-password', 'Lagon-bleu7');
		await check('share-downloads-on');
		await type('share-downloads', '2');
		await submit();
		expect(create).toHaveBeenCalledTimes(1);
		const request = create.mock.calls[0][0];
		expect(request).toMatchObject({
			kind: 'share',
			nodeId: 'e1',
			password: 'Lagon-bleu7',
			maxDownloads: 2
		});
		expect(typeof request.expiresAt).toBe('string');
		expect(byId<HTMLInputElement>('share-url').value).toBe('https://orrby.example/s/abc');
		expect(sharing.changes).toBe(1);
		expect(explorer.reload).toHaveBeenCalled();
	});

	it('copies the address on "Copy"', async () => {
		vi.spyOn(api, 'createLink').mockResolvedValue({
			link: link(),
			url: 'https://o.example/s/x'
		});
		const writeText = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		await open(file);
		await submit();
		const copy = [...document.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === 'Copy'
		)!;
		copy.click();
		await settle();
		expect(writeText).toHaveBeenCalledWith('https://o.example/s/x');
	});
});

describe('what it refuses', () => {
	it('a short password is told under the field, and nothing is sent', async () => {
		const create = vi.spyOn(api, 'createLink');
		await open(file);
		await check('share-password-on');
		await type('share-password', 'abc');
		await submit();
		expect(create).not.toHaveBeenCalled();
		expect(byId('share-password-error').textContent).toContain('8');
		expect(byId('share-password').getAttribute('aria-invalid')).toBe('true');
	});

	it('a password without each kind of character is told under the field, with the rule', async () => {
		const create = vi.spyOn(api, 'createLink');
		await open(file);
		await check('share-password-on');
		expect(byId('share-password').getAttribute('aria-describedby')).toBe('share-password-hint');
		expect(byId('share-password-hint').textContent).toContain('8');
		await type('share-password', 'lagon-bleu7');
		await submit();
		expect(create).not.toHaveBeenCalled();
		expect(byId('share-password-error').textContent).toMatch(/upper-case/);
		expect(byId('share-password').getAttribute('aria-describedby')).toBe(
			'share-password-error share-password-hint'
		);
	});

	it('a date in the past is refused before the server is asked', async () => {
		const create = vi.spyOn(api, 'createLink');
		await open(file);
		byId<HTMLSelectElement>('share-expiry').value = 'date';
		byId('share-expiry').dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		await type('share-date', '2020-01-01');
		await submit();
		expect(create).not.toHaveBeenCalled();
		expect(byId('share-expiresAt-error')).not.toBeNull();
	});

	it('tells in words that the permission was taken away since the page loaded', async () => {
		vi.spyOn(api, 'createLink').mockRejectedValue(
			new ApiError(403, 'link_not_allowed', 'You may not create links.')
		);
		await open(file);
		await submit();
		expect(document.querySelector('[data-testid="share-failure"]')?.textContent).toContain(
			'may not create links'
		);
		expect(text()).not.toContain('link_not_allowed');
	});

	it("puts the server's field errors under their fields", async () => {
		vi.spyOn(api, 'createLink').mockRejectedValue(
			new ApiError(422, 'validation', 'bad', { fields: { maxDownloads: 'invalid' } })
		);
		await open(file);
		await check('share-downloads-on');
		await submit();
		expect(byId('share-maxDownloads-error')).not.toBeNull();
	});
});

describe('editing a link', () => {
	it('sends only what changed, and keeps the password when the field stays empty', async () => {
		const update = vi.spyOn(api, 'updateLink').mockResolvedValue(link());
		await open({
			mode: 'edit',
			link: link({ hasPassword: true, maxDownloads: 5, expiresAt: '2030-01-01T10:00:00Z' })
		});
		await type('share-downloads', '8');
		await submit();
		expect(update).toHaveBeenCalledWith(9, { maxDownloads: 8 });
		expect(sharing.dialog).toBeNull();
	});
});

// Owner's decision, 2026-12-02: a creator who could no longer create the
// link changes none of its options; turning it off stays on the Shared page.
describe('a link whose creator lost the right to share', () => {
	const fields = () => [
		...document.querySelectorAll<HTMLInputElement | HTMLSelectElement>(
			'form input, form select'
		)
	];
	const saveButton = () =>
		[...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Save');

	it('tells the server refusal in the dialog and makes the fields read only', async () => {
		const update = vi
			.spyOn(api, 'updateLink')
			.mockRejectedValue(
				new ApiError(403, 'link_options_locked', 'You can no longer share this item.')
			);
		await open({ mode: 'edit', link: link({ maxDownloads: 5 }) });
		await type('share-downloads', '8');
		await submit();
		expect(update).toHaveBeenCalledTimes(1);
		const failure = document.querySelector('[data-testid="share-failure"]');
		expect(failure?.getAttribute('role')).toBe('alert');
		expect(failure?.textContent?.trim()).toBe(m.share_err_options_locked());
		expect(fields().every((f) => f.matches(':disabled'))).toBe(true);
		expect(saveButton()).toBeUndefined();
		expect(sharing.dialog).not.toBeNull();
		expect(sharing.changes).toBe(1);
	});

	it('shows the link again after the refusal, not what was typed, and moves the focus into the dialog', async () => {
		vi.spyOn(api, 'updateLink').mockRejectedValue(
			new ApiError(403, 'link_options_locked', 'You can no longer share this item.')
		);
		await open({ mode: 'edit', link: link({ maxDownloads: 5 }) });
		await type('share-downloads', '8');
		await submit();
		expect(byId<HTMLInputElement>('share-downloads').value).toBe('5');
		const active = document.activeElement;
		expect(active?.closest('[role="dialog"]')).not.toBeNull();
		expect(active?.textContent?.trim()).toBe(m.action_close());
	});

	it('puts the focus on a control that can take it when it opens locked', async () => {
		await open({ mode: 'edit', link: link({ optionsLocked: true, maxDownloads: 5 }) });
		const active = document.activeElement as HTMLElement | null;
		expect(active?.closest('[role="dialog"]')).not.toBeNull();
		expect(active?.matches(':disabled')).toBe(false);
		expect(active?.tagName).toBe('BUTTON');
	});

	it('sends nothing when a changed field is submitted on a locked link', async () => {
		const update = vi.spyOn(api, 'updateLink').mockResolvedValue(link());
		await open({ mode: 'edit', link: link({ optionsLocked: true, maxDownloads: 5 }) });
		// What the person typed before the lock was known: a changed field, a real update.
		await type('share-downloads', '8');
		await submit();
		expect(update).not.toHaveBeenCalled();
	});

	it('offers Disable on a locked link: it closes and asks the Shared page to turn it off', async () => {
		const locked = link({ optionsLocked: true });
		await open({ mode: 'edit', link: locked });
		const turnOff = [...document.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.shared_disable_confirm()
		);
		expect(turnOff?.getAttribute('type')).toBe('button');
		turnOff?.click();
		await settle();
		expect(sharing.disableRequest).toEqual(locked);
		expect(sharing.dialog).toBeNull();
	});

	it('offers no Disable while the link can be edited', async () => {
		await open({ mode: 'edit', link: link() });
		expect(
			[...document.querySelectorAll('button')].some(
				(b) => b.textContent?.trim() === m.shared_disable_confirm()
			)
		).toBe(false);
	});

	it('says so on opening, with read-only fields and nothing to save', async () => {
		const update = vi.spyOn(api, 'updateLink');
		await open({
			mode: 'edit',
			link: link({ optionsLocked: true, state: 'broken', hasPassword: true })
		});
		expect(text()).toContain(m.share_err_options_locked());
		expect(fields().length).toBeGreaterThan(0);
		expect(fields().every((f) => f.matches(':disabled'))).toBe(true);
		expect(saveButton()).toBeUndefined();
		await submit();
		expect(update).not.toHaveBeenCalled();
	});

	it('leaves a link its creator may share as it was', async () => {
		await open({ mode: 'edit', link: link() });
		expect(document.querySelector('[data-testid="share-locked"]')).toBeNull();
		expect(fields().some((f) => f.matches(':disabled'))).toBe(false);
		expect(saveButton()).toBeDefined();
	});
});
