import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import Host from './NameInputHost.test-host.svelte';

/*
 * The dialog that asks for the name of a calendar or a list (create, rename):
 * the checklist of every dialog of the app (focus on the field, Tab stays
 * inside, Escape closes, the focus goes back to the opener), and what Save does.
 */

let mounted: object[] = [];
afterEach(() => {
	for (const c of mounted) void unmount(c);
	mounted = [];
	document.body.innerHTML = '';
});

async function settle(ms = 20) {
	for (let i = 0; i < 4; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, ms));
	}
}

const dialogs = () => [
	...document.querySelectorAll<HTMLElement>('[role="dialog"][data-state="open"]')
];
const field = () => document.querySelector<HTMLInputElement>('[role="dialog"] input')!;
const save = () =>
	[...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
		(b) => b.textContent?.trim() === m.action_save()
	)!;

async function open(onsubmit = vi.fn(async () => {}), initial = '') {
	mounted.push(mount(Host, { target: document.body, props: { onsubmit, initial } }));
	const opener = document.getElementById('opener') as HTMLButtonElement;
	opener.focus();
	opener.click();
	await settle();
	return { onsubmit, opener };
}

function type(value: string) {
	const input = field();
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

function key(target: EventTarget, name: string) {
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
	);
}

describe('the checklist of a dialog', () => {
	it('puts the focus on the field of the name', async () => {
		await open();
		expect(document.activeElement).toBe(field());
	});

	it('keeps Tab inside: from the last control it wraps, and the focus cannot leave', async () => {
		const { opener } = await open();
		const dialog = dialogs()[0];
		const controls = [...dialog.querySelectorAll<HTMLElement>('button, input')].filter(
			(n) => !n.hasAttribute('disabled')
		);
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
		opener.focus();
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
	});

	it('closes on Escape and gives the focus back to the button that opened it', async () => {
		const { opener, onsubmit } = await open();
		key(document.activeElement ?? document.body, 'Escape');
		await settle();
		expect(dialogs()).toHaveLength(0);
		expect(document.activeElement).toBe(opener);
		expect(onsubmit).not.toHaveBeenCalled();
	});
});

describe('Save', () => {
	it('starts from the current name when renaming, and sends it trimmed', async () => {
		const { onsubmit } = await open(
			vi.fn(async () => {}),
			'Travail'
		);
		expect(field().value).toBe('Travail');
		type('  Famille ');
		save().click();
		await settle();
		expect(onsubmit).toHaveBeenCalledExactlyOnceWith('Famille');
		expect(dialogs()).toHaveLength(0);
	});

	it('is off for an empty name', async () => {
		await open();
		expect(save().disabled).toBe(true);
		type('   ');
		expect(save().disabled).toBe(true);
		type('Sport');
		expect(save().disabled).toBe(false);
	});

	it('stays open, with the name kept, when the caller refuses', async () => {
		const { onsubmit } = await open(
			vi.fn(async () => {
				throw new Error('refused');
			})
		);
		type('Sport');
		save().click();
		await settle();
		expect(onsubmit).toHaveBeenCalledTimes(1);
		expect(dialogs()).toHaveLength(1);
		expect(field().value).toBe('Sport');
	});
});
