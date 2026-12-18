import { mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { resetWord } from '#lib/storage/vault.ts';
import { click, settle, storage } from './move/move-fixtures.ts';
import VaultResetDialog from './VaultResetDialog.svelte';

/*
 * The reset of the secrets store while files are encrypted: the recovery key
 * is required (a field, and the sentence that says why), the word to type is
 * still asked, and a refusal of the key is said. Without encryption the
 * dialog is what it was.
 */
let instance: object | null = null;
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
});

async function show(encrypted: boolean, onreset = vi.fn().mockResolvedValue(undefined)) {
	instance = mount(VaultResetDialog, {
		target: document.body,
		props: {
			open: true,
			vault: storage().vault,
			backend: 's3',
			encrypted,
			onreset
		}
	});
	await settle();
	return onreset;
}

const field = () => document.getElementById('vault-reset-recovery') as HTMLTextAreaElement | null;
const word = () => document.getElementById('vault-reset-word') as HTMLInputElement;
const confirm = () =>
	[...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.textContent?.trim() === m.admin_vault_reset_confirm()
	)!;
function type(element: HTMLInputElement | HTMLTextAreaElement, value: string) {
	element.value = value;
	element.dispatchEvent(new Event('input', { bubbles: true }));
}

describe('with encrypted files', () => {
	it('opens with the focus on the recovery key, the first control', async () => {
		await show(true);
		expect(document.activeElement).toBe(field());
		expect(document.activeElement).not.toBe(word());
	});

	it('shows the recovery key field and says why', async () => {
		await show(true);
		expect(field()).not.toBeNull();
		expect(document.body.textContent).toContain(m.vault_reset_recovery_text());
		expect(
			document.querySelector('label[for="vault-reset-recovery"]')?.textContent?.trim()
		).toBe(m.vault_reset_recovery_label());
	});

	it('keeps the button off until the key is given, even with the word typed', async () => {
		await show(true);
		type(word(), resetWord());
		await settle();
		expect(confirm().disabled).toBe(true);
	});

	it('sends the key with the fingerprint', async () => {
		const onreset = await show(true);
		type(field()!, 'made-up recovery text 3f9a1c7d52be08a4');
		type(word(), resetWord());
		await settle();
		click(confirm());
		await settle();
		expect(onreset).toHaveBeenCalledWith('fp-0-0', 'made-up recovery text 3f9a1c7d52be08a4');
	});

	it('says a refused key', async () => {
		const onreset = vi
			.fn()
			.mockRejectedValue(
				new ApiError(422, 'validation', 'invalid', { fields: { recoveryKey: 'invalid' } })
			);
		await show(true, onreset);
		type(field()!, 'wrong');
		type(word(), resetWord());
		await settle();
		click(confirm());
		await settle();
		expect(document.body.textContent).toContain(m.vault_reset_recovery_wrong());
	});
});

describe('without encryption', () => {
	it('has no recovery key field', async () => {
		await show(false);
		expect(field()).toBeNull();
		expect(document.body.textContent).not.toContain(m.vault_reset_recovery_text());
	});
});

describe('without encryption', () => {
	it('opens with the focus on the word to type', async () => {
		await show(false);
		expect(document.activeElement).toBe(word());
	});
});
