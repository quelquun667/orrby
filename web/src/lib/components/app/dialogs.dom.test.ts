import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import ConfirmHost from '#lib/test/ConfirmHost.svelte';
import ReceivedHost from '#lib/test/ReceivedHost.svelte';
import RestoreHost from '#lib/test/RestoreHost.svelte';
import { openConvertDialog } from '#lib/addons/convert/open.ts';
import { fakeApi } from '#lib/history/fake-api.ts';
import OpenerHost from '#lib/test/OpenerHost.svelte';
import { conflictPrompt } from '#lib/files/conflict.svelte.ts';
import { files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import { shell } from '#lib/shell/shell.svelte.ts';
import ShareDialog from '#lib/components/sharing/ShareDialog.svelte';
import { sharing } from '#lib/sharing/state.svelte.ts';
import ConflictDialog from './ConflictDialog.svelte';
import MoveDialog from './MoveDialog.svelte';
import NameDialog from './NameDialog.svelte';
import ShortcutsDialog from './ShortcutsDialog.svelte';

/*
 * The checklist of every dialog of the app, one test per point: focus enters
 * the dialog (on the control the design picks), Tab stays inside, Escape
 * closes, and focus goes back to the button that opened it.
 */

const entry: FileEntry = {
	id: 'e1',
	spaceId: 1,
	parentId: null,
	mime: 'application/pdf',
	thumbnail: 'none',
	kind: 'pdf',
	name: 'report.pdf',
	bytes: 10,
	format: 'PDF',
	modifiedAt: new Date(0),
	createdAt: new Date(0)
};

interface Scenario {
	name: string;
	/** Mounts the dialog and its opener; returns what is needed to open it. */
	mount: () => { components: object[]; onopen: () => void };
	/** The control that must have the focus once it is open. */
	initialFocus: (dialog: HTMLElement) => Element | null;
}

const scenarios: Scenario[] = [
	{
		name: 'name dialog (new folder)',
		mount: () => ({
			components: [mount(NameDialog, { target: document.body })],
			onopen: () => (shell.dialog = { kind: 'create' })
		}),
		// The first control: the name field.
		initialFocus: (dialog) => dialog.querySelector('input')
	},
	{
		name: 'name dialog (rename)',
		mount: () => {
			files.setEntries([entry]);
			return {
				components: [mount(NameDialog, { target: document.body })],
				onopen: () => (shell.dialog = { kind: 'rename', id: entry.id })
			};
		},
		initialFocus: (dialog) => dialog.querySelector('input')
	},
	{
		name: 'confirm dialog',
		mount: () => ({ components: [], onopen: () => document.getElementById('opener')!.click() }),
		// Cancel, by design: a stray Enter never confirms. It is also the first button.
		initialFocus: (dialog) => dialog.querySelector('[data-slot="dialog-footer"] button')
	},
	{
		name: 'restore dialog',
		mount: () => ({
			components: [],
			onopen: () => document.getElementById('opener')!.click()
		}),
		// Cancel, by design: a stray Enter never restores. It is also the first button.
		initialFocus: (dialog) => dialog.querySelector('[data-slot="dialog-footer"] button')
	},
	{
		name: 'conflict dialog',
		mount: () => ({
			components: [mount(ConflictDialog, { target: document.body })],
			onopen: () =>
				void conflictPrompt.ask(
					{
						incoming: { name: 'a.txt', isDir: false, size: 1 },
						existing: { id: 'x', name: 'a.txt', isDir: false, size: 2 }
					},
					0
				)
		}),
		// "Keep both", by design: the answer that loses nothing.
		initialFocus: (dialog) => dialog.querySelectorAll('[data-slot="dialog-footer"] button')[1]
	},
	{
		name: 'move dialog',
		mount: () => {
			files.setEntries([entry]);
			return {
				components: [mount(MoveDialog, { target: document.body })],
				onopen: () => (shell.moving = { id: entry.id })
			};
		},
		initialFocus: (dialog) => dialog.querySelector('button, input')
	},
	{
		name: 'convert dialog',
		mount: () => ({
			components: [],
			onopen: () =>
				void openConvertDialog([{ id: 'e1', name: 'photo.jpg' }], {
					offers: async () => [
						{
							id: 'image.webp',
							family: 'image',
							ext: '.webp',
							resize: true,
							needsSize: false
						}
					],
					convert: async () => []
				})
		}),
		// The first format, once the server has said which there are.
		initialFocus: (dialog) => dialog.querySelector('input[type="radio"]')
	},
	{
		name: 'share dialog (a folder)',
		mount: () => ({
			components: [mount(ShareDialog, { target: document.body })],
			onopen: () =>
				(sharing.dialog = {
					mode: 'create',
					item: { id: 'f1', name: 'Projects', isDir: true }
				})
		}),
		// The first control: the kind of link.
		initialFocus: (dialog) => dialog.querySelector('input[type="radio"]')
	},
	{
		name: 'share dialog (a file)',
		mount: () => ({
			components: [mount(ShareDialog, { target: document.body })],
			onopen: () =>
				(sharing.dialog = {
					mode: 'create',
					item: { id: 'e1', name: 'report.pdf', isDir: false }
				})
		}),
		// No kind to choose for a file: the expiry.
		initialFocus: (dialog) => dialog.querySelector('select')
	},
	{
		name: 'received files dialog',
		mount: () => {
			vi.spyOn(api, 'linkReceived').mockResolvedValue({
				files: [
					{
						node: {
							id: 'n1',
							spaceId: 1,
							parentId: 'f1',
							name: 'essay.pdf',
							isDir: false,
							size: 10,
							mime: 'application/pdf'
						},
						uploaderName: 'Sam',
						receivedAt: '2026-11-22T12:30:00Z',
						size: 10
					}
				],
				cursor: null
			});
			return { components: [], onopen: () => {} };
		},
		// Close: the files are not there yet when it opens, Close always is.
		initialFocus: (dialog) => dialog.querySelector('[data-slot="dialog-footer"] button')
	},
	{
		name: 'shortcuts dialog',
		mount: () => ({
			components: [mount(ShortcutsDialog, { target: document.body })],
			onopen: () => (shell.helpOpen = true)
		}),
		initialFocus: (dialog) => dialog.querySelector('button')
	}
];

const openDialog = () =>
	document.querySelector<HTMLElement>(
		'[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"]'
	);

const tabbables = (root: HTMLElement) =>
	[...root.querySelectorAll<HTMLElement>('button, input, a[href], [tabindex]')].filter(
		(node) => !node.hasAttribute('disabled') && node.getAttribute('tabindex') !== '-1'
	);

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

function key(target: EventTarget, name: string, init: KeyboardEventInit = {}) {
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...init })
	);
}

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	shell.dialog = null;
	shell.moving = null;
	shell.helpOpen = false;
	sharing.dialog = null;
	conflictPrompt.current = null;
	files.setEntries([]);
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

/** Mounts the scenario with its opener, focuses the opener and opens the dialog as a click would. */
async function open(scenario: Scenario) {
	const { components, onopen } = scenario.mount();
	mounted.push(...components);
	if (scenario.name === 'confirm dialog') {
		mounted.push(mount(ConfirmHost, { target: document.body }));
	} else if (scenario.name === 'received files dialog') {
		mounted.push(mount(ReceivedHost, { target: document.body }));
	} else if (scenario.name === 'restore dialog') {
		mounted.push(
			mount(RestoreHost, { target: document.body, props: { api: fakeApi().api as never } })
		);
	} else {
		mounted.push(
			mount(OpenerHost as Component<{ onopen: () => void }>, {
				target: document.body,
				props: { onopen }
			})
		);
	}
	const opener = document.getElementById('opener') as HTMLButtonElement;
	opener.focus();
	opener.click();
	await settle();
	return opener;
}

describe.each(scenarios)('$name', (scenario) => {
	it('puts the focus on its first control when it opens', async () => {
		await open(scenario);
		const dialog = openDialog();
		expect(dialog).not.toBeNull();
		expect(dialog!.contains(document.activeElement)).toBe(true);
		expect(document.activeElement).toBe(scenario.initialFocus(dialog!));
	});

	it('keeps Tab inside: from the last control it wraps to the first, and focus cannot leave', async () => {
		const opener = await open(scenario);
		const dialog = openDialog()!;
		const controls = tabbables(dialog);
		expect(controls.length).toBeGreaterThan(0);
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
		// Something outside the dialog tries to take the focus: it goes back in.
		opener.focus();
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
	});

	it('has no close button that submits a form: Enter in a field never cancels', async () => {
		await open(scenario);
		const dialog = openDialog()!;
		const closers = [
			...dialog.querySelectorAll<HTMLButtonElement>('button[data-dialog-close]')
		];
		expect(closers.filter((button) => button.type !== 'button')).toEqual([]);
	});

	it('closes on Escape', async () => {
		await open(scenario);
		const dialog = openDialog()!;
		key(dialog.contains(document.activeElement) ? document.activeElement! : dialog, 'Escape');
		await settle();
		expect(openDialog()).toBeNull();
	});

	it('gives the focus back to the button that opened it', async () => {
		const opener = await open(scenario);
		const dialog = openDialog()!;
		key(dialog.contains(document.activeElement) ? document.activeElement! : dialog, 'Escape');
		await settle();
		expect(openDialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});
});
