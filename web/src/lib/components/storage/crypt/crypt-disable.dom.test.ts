import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import { button, click, settle } from '../move/move-fixtures.ts';
import { enc } from './crypt-fixtures.ts';
import Host from './CryptHost.test-host.svelte';

/*
 * The window that turns the encryption off: its sentence, the extra sentence
 * while an old S3 storage that is itself encrypted is kept (B-B15), and what
 * a dialog owes the person (focus in, Tab kept inside, Escape closes, focus
 * given back).
 */
let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const dialog = () => document.querySelector<HTMLElement>('[data-slot="dialog-content"]');

async function opened(oldKept: boolean, onconfirm = vi.fn()) {
	mounted.push(
		mount(Host, {
			target: document.body,
			props: {
				kind: 'disable',
				encryption: enc({ state: 'on' }),
				oldKept,
				onconfirm,
				onstarted: vi.fn()
			}
		})
	);
	flushSync();
	const opener = document.querySelector<HTMLButtonElement>('[data-testid="opener"]')!;
	opener.focus();
	click(opener);
	await settle();
	return { opener, onconfirm };
}

describe('the sentences', () => {
	it('says the files will be decrypted and the key no longer used', async () => {
		await opened(false);
		expect(dialog()?.textContent).toContain(m.crypt_disable_text());
		expect(dialog()?.textContent).toContain(m.crypt_disable_title());
	});

	it('does not talk about an old storage when none is kept', async () => {
		await opened(false);
		expect(dialog()?.textContent).not.toContain(m.crypt_disable_old_storage());
	});

	it('says an old storage stays encrypted, and to keep the recovery key', async () => {
		await opened(true);
		expect(dialog()?.textContent).toContain(m.crypt_disable_old_storage());
	});

	it('turns off only on the confirming button', async () => {
		const { onconfirm } = await opened(false);
		expect(onconfirm).not.toHaveBeenCalled();
		click(button(m.crypt_disable_confirm()));
		await settle();
		expect(onconfirm).toHaveBeenCalledOnce();
	});
});

describe('the window as a dialog', () => {
	it('puts the focus on its first control, the safe answer', async () => {
		await opened(false);
		expect(dialog()?.contains(document.activeElement)).toBe(true);
		expect((document.activeElement as HTMLElement).textContent?.trim()).toBe(m.action_cancel());
	});

	it('keeps Tab inside the window', async () => {
		await opened(false);
		const controls = [...dialog()!.querySelectorAll<HTMLElement>('button:not(:disabled)')];
		const last = controls.at(-1)!;
		last.focus();
		last.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }));
		await settle();
		expect(dialog()?.contains(document.activeElement)).toBe(true);
		expect(document.activeElement).not.toBe(document.body);
	});

	it('closes on Escape and gives the focus back to the button that opened it', async () => {
		const { opener, onconfirm } = await opened(false);
		document.activeElement?.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
		expect(onconfirm).not.toHaveBeenCalled();
	});
});
