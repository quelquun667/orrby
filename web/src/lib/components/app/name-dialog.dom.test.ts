import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import { ApiError } from '#lib/api/client.ts';
import { Toaster } from '#lib/components/ui/sonner/index.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import { shell } from '#lib/shell/shell.svelte.ts';
import OpenerHost from '#lib/test/OpenerHost.svelte';
import NameDialog from './NameDialog.svelte';

/*
 * The name dialog closes as soon as the name passes the rules of this screen
 * and is not already in the folder shown; the server answers afterwards. A
 * refusal comes back as a toast whose action reopens the dialog with the name
 * typed and the reason under the field.
 */

function entry(id: string, name: string, parentId: string | null = null): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId,
		mime: 'application/pdf',
		thumbnail: 'none',
		kind: 'pdf',
		name,
		bytes: 10,
		format: 'PDF',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

const taken = () => new ApiError(422, 'validation', 'taken', { fields: { name: 'taken' } });

let mounted: object[] = [];
let showing = true;

beforeEach(() => {
	showing = true;
	files.setEntries([entry('a', 'report.pdf'), entry('b', 'plan.pdf')]);
	vi.spyOn(explorer, 'target', 'get').mockReturnValue({ spaceId: 1, parentId: null });
	vi.spyOn(explorer, 'isShowing').mockImplementation(() => showing);
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	shell.dialog = null;
	files.setEntries([]);
	toast.dismiss();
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

const openDialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const field = () => document.getElementById('entry-name') as HTMLInputElement;
const fieldError = () => document.getElementById('entry-name-error')?.textContent ?? null;
const submitButton = () => document.querySelector<HTMLButtonElement>('button[type="submit"]')!;

/** Mounts the dialog and its opener, and opens it as a click on the opener would. */
async function open(dialog: NonNullable<typeof shell.dialog>) {
	mounted.push(
		mount(Toaster, { target: document.body }),
		mount(NameDialog, { target: document.body }),
		mount(OpenerHost as Component<{ onopen: () => void }>, {
			target: document.body,
			props: { onopen: () => (shell.dialog = dialog) }
		})
	);
	const opener = document.getElementById('opener') as HTMLButtonElement;
	opener.focus();
	opener.click();
	await settle();
	return opener;
}

async function typeAndSubmit(name: string) {
	field().value = name;
	field().dispatchEvent(new Event('input', { bubbles: true }));
	await settle();
	submitButton().click();
	await settle();
}

const liveToasts = () =>
	[...document.querySelectorAll('[data-sonner-toast]')].filter(
		(node) => node.getAttribute('data-removed') !== 'true'
	);
const toastButton = (label: string) =>
	liveToasts()
		.flatMap((node) => [...node.querySelectorAll('button')])
		.find((button) => button.textContent?.trim() === label);

describe('closing at once', () => {
	it('a rename closes the dialog before the server answers', async () => {
		const rename = vi.spyOn(explorer, 'rename').mockReturnValue(new Promise(() => {}));
		await open({ kind: 'rename', id: 'a' });
		await typeAndSubmit('summary.pdf');
		expect(rename).toHaveBeenCalledWith('a', 'summary.pdf');
		expect(shell.dialog).toBeNull();
		expect(openDialog()).toBeNull();
	});

	it('a new folder closes the dialog before the server answers', async () => {
		const create = vi.spyOn(explorer, 'createFolder').mockReturnValue(new Promise(() => {}));
		await open({ kind: 'create' });
		await typeAndSubmit('Invoices');
		expect(create).toHaveBeenCalledWith('Invoices');
		expect(shell.dialog).toBeNull();
		expect(openDialog()).toBeNull();
	});

	it('gives the focus back to what opened the dialog', async () => {
		vi.spyOn(explorer, 'rename').mockResolvedValue();
		const opener = await open({ kind: 'rename', id: 'a' });
		await typeAndSubmit('summary.pdf');
		expect(openDialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});

	it('closes without a request when the name did not change', async () => {
		const rename = vi.spyOn(explorer, 'rename');
		await open({ kind: 'rename', id: 'a' });
		await typeAndSubmit('report.pdf');
		expect(rename).not.toHaveBeenCalled();
		expect(openDialog()).toBeNull();
	});

	it('compares as the server does: another case is another name', async () => {
		const rename = vi.spyOn(explorer, 'rename').mockResolvedValue();
		await open({ kind: 'rename', id: 'a' });
		await typeAndSubmit('PLAN.pdf');
		expect(rename).toHaveBeenCalledWith('a', 'PLAN.pdf');
		expect(openDialog()).toBeNull();
	});
});

describe('a name this screen refuses', () => {
	it('keeps a rename open with the reason, and sends nothing, for a name the folder shows', async () => {
		const rename = vi.spyOn(explorer, 'rename');
		await open({ kind: 'rename', id: 'a' });
		await typeAndSubmit('plan.pdf');
		expect(rename).not.toHaveBeenCalled();
		expect(openDialog()).not.toBeNull();
		expect(fieldError()).toBe(m.err_name_taken());
		expect(liveToasts()).toHaveLength(0);
	});

	it('keeps a new folder open with the reason, and sends nothing, for a name the folder shows', async () => {
		const create = vi.spyOn(explorer, 'createFolder');
		await open({ kind: 'create' });
		await typeAndSubmit('report.pdf');
		expect(create).not.toHaveBeenCalled();
		expect(openDialog()).not.toBeNull();
		expect(fieldError()).toBe(m.err_name_taken());
	});

	it('keeps the dialog open for a name that breaks a rule', async () => {
		const create = vi.spyOn(explorer, 'createFolder');
		await open({ kind: 'create' });
		await typeAndSubmit('a/b');
		expect(create).not.toHaveBeenCalled();
		expect(openDialog()).not.toBeNull();
		expect(fieldError()).toBe(m.err_name_invalid());
	});
});

describe('the server refuses after the dialog closed', () => {
	it('a rename: a toast with the reason and a Rename action that reopens the dialog with the name and the reason', async () => {
		vi.spyOn(explorer, 'rename').mockRejectedValue(taken());
		await open({ kind: 'rename', id: 'a' });
		await typeAndSubmit('summary.pdf');
		expect(openDialog()).toBeNull();
		expect(document.body.textContent).toContain(m.err_name_taken());
		const again = toastButton(m.action_rename());
		expect(again).toBeDefined();
		again!.click();
		await settle();
		expect(openDialog()).not.toBeNull();
		expect(field().value).toBe('summary.pdf');
		expect(fieldError()).toBe(m.err_name_taken());
		expect(document.activeElement).toBe(field());
	});

	it('a new folder: a Retry action reopens the dialog with the name and the reason', async () => {
		vi.spyOn(explorer, 'createFolder').mockRejectedValue(new ApiError(500, 'internal', 'boom'));
		await open({ kind: 'create' });
		await typeAndSubmit('Invoices');
		expect(document.body.textContent).toContain(m.err_generic());
		toastButton(m.action_retry())!.click();
		await settle();
		expect(field().value).toBe('Invoices');
		expect(fieldError()).toBe(m.err_generic());
		// Typing clears the reason, as in any opening of the dialog.
		field().dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		expect(fieldError()).toBeNull();
	});

	it('a reopened dialog sends the name again', async () => {
		const rename = vi
			.spyOn(explorer, 'rename')
			.mockRejectedValueOnce(new ApiError(500, 'internal', 'boom'))
			.mockResolvedValue();
		await open({ kind: 'rename', id: 'a' });
		await typeAndSubmit('summary.pdf');
		toastButton(m.action_rename())!.click();
		await settle();
		submitButton().click();
		await settle();
		expect(rename).toHaveBeenCalledTimes(2);
		expect(rename).toHaveBeenLastCalledWith('a', 'summary.pdf');
		expect(openDialog()).toBeNull();
	});

	it('offers no action once the row is gone', async () => {
		vi.spyOn(explorer, 'rename').mockImplementation(async () => {
			files.setEntries([]);
			throw taken();
		});
		await open({ kind: 'rename', id: 'a' });
		await typeAndSubmit('summary.pdf');
		expect(document.body.textContent).toContain(m.err_name_taken());
		expect(toastButton(m.action_rename())).toBeUndefined();
	});

	it('offers no action once the folder was left', async () => {
		vi.spyOn(explorer, 'createFolder').mockImplementation(async () => {
			showing = false;
			throw taken();
		});
		await open({ kind: 'create' });
		await typeAndSubmit('Invoices');
		expect(document.body.textContent).toContain(m.err_name_taken());
		expect(toastButton(m.action_retry())).toBeUndefined();
	});
});
