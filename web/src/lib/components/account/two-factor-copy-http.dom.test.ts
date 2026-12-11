import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import Host from './TwoFactorDialogHost.test-host.svelte';
import type { TwoFactorMode } from './TwoFactorDialog.svelte';

/*
 * The recovery codes on a page served over plain HTTP (no navigator.clipboard):
 * the Copy button copies the ten codes, one per line, from inside the dialog,
 * and says "Copied" only when the copy worked.
 */

const codes = Array.from({ length: 10 }, (_, i) => `AAAA-BBBB-CC${String(i).padStart(2, '2')}`);
let component: object | undefined;
let copied: string[];

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

beforeEach(async () => {
	copied = [];
	vi.spyOn(api, 'twoFactorRecoveryCodes').mockResolvedValue({ recoveryCodes: codes });
	Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
	Object.defineProperty(document, 'execCommand', {
		value: vi.fn(() => {
			const area = document.activeElement;
			// A real focus trap keeps the focus out of a field that is not in the dialog.
			if (!(area instanceof HTMLTextAreaElement) || !area.closest('[role="dialog"]'))
				return false;
			copied.push(area.value);
			return true;
		}),
		configurable: true
	});
	component = mount(Host as Component<{ mode: TwoFactorMode }>, {
		target: document.body,
		props: { mode: 'codes' }
	});
	(document.getElementById('opener') as HTMLButtonElement).click();
	await settle();
	const dialog = document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]')!;
	const input = document.getElementById('twofa-password') as HTMLInputElement;
	input.value = 'a long enough password';
	input.dispatchEvent(new Event('input', { bubbles: true }));
	const code = document.getElementById('twofa-code') as HTMLInputElement | null;
	if (code) {
		code.value = '123456';
		code.dispatchEvent(new Event('input', { bubbles: true }));
	}
	flushSync();
	dialog
		.querySelector('form')!
		.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
	await settle();
});

afterEach(() => {
	if (component) void unmount(component);
	document.body.innerHTML = '';
	Reflect.deleteProperty(document, 'execCommand');
	vi.restoreAllMocks();
});

const labels = () => [...document.querySelectorAll('button')].map((b) => b.textContent?.trim());
const copyButton = () =>
	[...document.querySelectorAll('button')].find(
		(b) => b.textContent?.trim() === m.twofa_codes_copy()
	)!;

describe('Copy the recovery codes on plain HTTP', () => {
	it('copies the codes, one per line, and then says Copied', async () => {
		expect(document.querySelectorAll('[role="dialog"] li')).toHaveLength(10);
		copyButton().click();
		await settle();
		expect(copied).toEqual([codes.join('\n')]);
		expect(labels()).toContain(m.twofa_codes_copied());
	});

	it('does not say Copied when nothing can copy, and keeps the codes on screen', async () => {
		vi.mocked(document.execCommand).mockReturnValue(false);
		copyButton().click();
		await settle();
		expect(labels()).not.toContain(m.twofa_codes_copied());
		expect(labels()).toContain(m.twofa_codes_copy());
		expect(document.querySelectorAll('[role="dialog"] li')).toHaveLength(10);
	});
});
