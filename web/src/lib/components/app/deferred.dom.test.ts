import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import OpenerHost from '#lib/test/OpenerHost.svelte';
import { shell } from '#lib/shell/shell.svelte.ts';
import Deferred from './Deferred.svelte';
import ShortcutsDialog from './ShortcutsDialog.svelte';

/*
 * A dialog whose code comes after the first paint (Deferred): asked for
 * before its code is there, it opens once the code arrives and behaves as
 * any dialog (focus inside, Escape, focus back); a code that could not be
 * fetched is fetched again when the network is back.
 */

type Module = { default: Component };

const openDialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	shell.helpOpen = false;
	document.body.innerHTML = '';
});

function mountOpener(): HTMLButtonElement {
	mounted.push(
		mount(OpenerHost as Component<{ onopen: () => void }>, {
			target: document.body,
			props: { onopen: () => (shell.helpOpen = true) }
		})
	);
	return document.getElementById('opener') as HTMLButtonElement;
}

describe('Deferred', () => {
	it('opens a dialog asked for before its code arrived, with the focus inside, and Escape gives it back', async () => {
		let release: (module: Module) => void = () => {};
		const load = vi.fn(() => new Promise<Module>((resolve) => (release = resolve)));
		const opener = mountOpener();
		mounted.push(mount(Deferred, { target: document.body, props: { load } }));
		opener.focus();
		opener.click();
		await settle();
		expect(load).toHaveBeenCalledTimes(1);
		expect(openDialog()).toBeNull();

		release({ default: ShortcutsDialog as Component });
		await settle();
		const dialog = openDialog();
		expect(dialog).not.toBeNull();
		expect(dialog!.contains(document.activeElement)).toBe(true);

		document.activeElement!.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
		);
		await settle();
		expect(openDialog()).toBeNull();
		expect(shell.helpOpen).toBe(false);
		expect(document.activeElement).toBe(opener);
	});

	it('fetches a code that failed again once the network is back', async () => {
		const load = vi
			.fn<() => Promise<Module>>()
			.mockRejectedValueOnce(new TypeError('Failed to fetch dynamically imported module'))
			.mockResolvedValue({ default: ShortcutsDialog as Component });
		shell.helpOpen = true;
		mounted.push(mount(Deferred, { target: document.body, props: { load } }));
		await settle();
		expect(load).toHaveBeenCalledTimes(1);
		expect(openDialog()).toBeNull();

		window.dispatchEvent(new Event('online'));
		await settle();
		expect(load).toHaveBeenCalledTimes(2);
		expect(openDialog()).not.toBeNull();
	});
});
