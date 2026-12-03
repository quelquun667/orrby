import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { NodeAccess, NodeAccessManaged } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import OpenerHost from '#lib/test/OpenerHost.svelte';
import PermissionsDialog from './PermissionsDialog.svelte';
import { openPermissions, permissions } from './state.svelte.ts';

/*
 * The Permissions window (#273): keyboard and focus, nothing sent before
 * "Save", the Save / Leave / Stay view with its error, no "No access" level,
 * and a reader who sees only their own access.
 */

const managed = (over: Partial<NodeAccessManaged> = {}): NodeAccessManaged => ({
	nodeId: 'n1',
	spaceId: 10,
	inherit: true,
	hidden: false,
	entries: [{ principal: { kind: 'user', id: 3, name: 'sami' }, level: 'read' }],
	inherited: [
		{
			principal: { kind: 'group', id: 1, name: 'Équipe' },
			level: 'write',
			fromNodeId: null,
			fromName: 'Projets'
		}
	],
	canChange: true,
	level: 'full',
	mounted: false,
	...over
});

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	permissions.entry = null;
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

function key(target: EventTarget, name: string) {
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
	);
}

const openDialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const tabbables = (root: HTMLElement) =>
	[...root.querySelectorAll<HTMLElement>('button, input, select, a[href], [tabindex]')].filter(
		(node) => !node.hasAttribute('disabled') && node.getAttribute('tabindex') !== '-1'
	);
const buttonNamed = (name: string) =>
	[...openDialog()!.querySelectorAll('button')].find((b) => b.textContent?.trim() === name)!;

async function open(answer: NodeAccess) {
	const read = vi.spyOn(api.teams.access, 'nodeAccess').mockResolvedValue(answer);
	vi.spyOn(api.teams.access, 'principals').mockResolvedValue({
		principals: [
			{ kind: 'group', id: 2, name: 'Compta' },
			{ kind: 'user', id: 3, name: 'sami' },
			{ kind: 'user', id: 4, name: 'camille' }
		]
	});
	const update = vi.spyOn(api.teams.access, 'updateNodeAccess');
	mounted.push(
		mount(OpenerHost as Component<{ onopen: () => void }>, {
			target: document.body,
			props: { onopen: () => openPermissions({ id: 'n1', name: 'Rapports', kind: 'folder' }) }
		}),
		mount(PermissionsDialog, { target: document.body })
	);
	const opener = document.getElementById('opener') as HTMLButtonElement;
	opener.focus();
	opener.click();
	await settle();
	return { opener, read, update };
}

const inheritBox = () =>
	[...openDialog()!.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')][0];

describe('the Permissions window', () => {
	it('puts the focus on its first control once the content is there', async () => {
		await open(managed());
		expect(document.activeElement).toBe(inheritBox());
	});

	it('keeps Tab inside and gives the focus back to the opener on close', async () => {
		const { opener } = await open(managed());
		const dialog = openDialog()!;
		const controls = tabbables(dialog);
		expect(controls.length).toBeGreaterThan(3);
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
		key(document.activeElement!, 'Escape');
		await settle();
		expect(openDialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});

	it('sends nothing before Save, and Enter saves', async () => {
		const { update } = await open(managed());
		update.mockResolvedValue(managed({ hidden: true }));
		const boxes = openDialog()!.querySelectorAll<HTMLInputElement>('input[type="checkbox"]');
		boxes[1].click();
		buttonNamed('camille').click();
		await settle();
		expect(update).not.toHaveBeenCalled();
		// Enter submits the form; its first submit button is Save.
		const form = openDialog()!.querySelector('form')!;
		expect(form.querySelector('button[type="submit"]')?.textContent).toContain(m.access_save());
		for (const b of form.querySelectorAll('button:not([type="submit"])')) {
			expect(b.getAttribute('type')).toBe('button');
		}
		form.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
		await settle();
		expect(update).toHaveBeenCalledTimes(1);
		expect(update.mock.calls[0][1]).toEqual({
			inherit: true,
			hidden: true,
			entries: [
				{ principal: { kind: 'user', id: 3 }, level: 'read' },
				{ principal: { kind: 'user', id: 4 }, level: 'read' }
			]
		});
	});

	it('offers no "No access" level, and says how to take an inherited access away', async () => {
		await open(managed());
		const options = [...openDialog()!.querySelectorAll('select option')].map((o) =>
			o.getAttribute('value')
		);
		expect(options).toEqual(['drop', 'read', 'write', 'full']);
		expect(openDialog()!.textContent).toContain(m.access_own_help());
	});

	it('offers people at once, without those already added, and a group is not a button', async () => {
		await open(managed());
		const dialog = openDialog()!;
		expect(buttonNamed('camille')).toBeTruthy();
		expect(buttonNamed(m.access_group({ name: 'Compta' }))).toBeTruthy();
		// sami has an entry: offered once only, as an entry.
		expect(
			[...dialog.querySelectorAll('button')].filter((b) => b.textContent?.trim() === 'sami')
		).toHaveLength(1);
		// The inherited group is plain text.
		expect(buttonNamed(m.access_group({ name: 'Équipe' }))).toBeUndefined();
		expect(dialog.textContent).toContain(m.access_group({ name: 'Équipe' }));
	});

	it('asks Save / Leave / Stay on close with changes, and shows a failed save there', async () => {
		const { update } = await open(managed());
		update.mockRejectedValue(new ApiError(503, 'space_offline', 'offline'));
		inheritBox().click(); // cutting: onCut is needed
		await settle();
		openDialog()!.querySelector<HTMLInputElement>('input[value="empty"]')!.click();
		await settle();
		key(document.activeElement!, 'Escape');
		await settle();
		expect(openDialog()!.querySelector('[role="alertdialog"]')).not.toBeNull();
		const names = [...openDialog()!.querySelectorAll('[role="alertdialog"] button')].map((b) =>
			b.textContent?.trim()
		);
		expect(names).toEqual([m.access_leave_cancel(), m.access_leave_discard(), m.access_save()]);
		buttonNamed(m.access_save()).click();
		await settle();
		expect(update).toHaveBeenCalledTimes(1);
		expect(update.mock.calls[0][1]).toMatchObject({ inherit: false, onCut: 'empty' });
		const alert = openDialog()!.querySelector('[role="alertdialog"] [role="alert"]');
		expect(alert?.textContent).toBe(m.access_error_generic());
	});

	it('says once that a cut needs a choice', async () => {
		const { update } = await open(managed());
		inheritBox().click();
		await settle();
		openDialog()!
			.querySelector('form')!
			.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
		await settle();
		expect(update).not.toHaveBeenCalled();
		const text = openDialog()!.textContent ?? '';
		expect(text.split(m.access_cut_choose()).length - 1).toBe(1);
		expect(text).toContain(m.access_cut_required());
	});

	it('shows a reader their own access only', async () => {
		const { opener } = await open({
			nodeId: 'n1',
			spaceId: 10,
			canChange: false,
			level: 'read'
		});
		const dialog = openDialog()!;
		expect(dialog.textContent).toContain(m.access_mine({ level: m.access_level_read() }));
		expect(dialog.querySelector('form')).toBeNull();
		expect(dialog.querySelector('select, input')).toBeNull();
		expect(api.teams.access.principals).not.toHaveBeenCalled();
		expect(document.activeElement?.textContent?.trim()).toBe(m.access_close());
		(document.activeElement as HTMLButtonElement).click();
		await settle();
		expect(document.activeElement).toBe(opener);
	});
});
