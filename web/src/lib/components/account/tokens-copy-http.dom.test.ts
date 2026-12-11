import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { ApiToken } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import AccountTokens from './AccountTokens.svelte';

/*
 * Account, "API tokens", on a page served over plain HTTP: there is no
 * navigator.clipboard, and the Copy button of a new token still copies the
 * secret and says so. When nothing can copy, it says that too.
 */
vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const secret = 'orb_tok_0123456789abcdef0123456789abcdef';
const token: ApiToken = {
	id: 3,
	name: 'backup',
	scope: 'read',
	state: 'active',
	createdAt: '2026-12-10T10:00:00Z',
	expiresAt: '2027-03-10T10:00:00Z',
	lastUsedAt: null,
	revokedAt: null
};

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
	vi.mocked(toast.success).mockClear();
	vi.mocked(toast.error).mockClear();
	vi.spyOn(api.teams.tokens, 'list').mockResolvedValue({ tokens: [] });
	vi.spyOn(api.teams.tokens, 'create').mockResolvedValue({ token, secret });
	Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
	Object.defineProperty(document, 'execCommand', {
		value: vi.fn(() => {
			copied.push((document.activeElement as HTMLTextAreaElement).value);
			return true;
		}),
		configurable: true
	});
	component = mount(AccountTokens, { target: document.body });
	await settle();
	const input = document.getElementById('token-name') as HTMLInputElement;
	input.value = 'backup';
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
	document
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

const copyButton = () =>
	[...document.querySelectorAll('button')].find(
		(b) => b.textContent?.trim() === m.tokens_copy()
	)!;

describe('Copy a new token on plain HTTP', () => {
	it('copies the secret and shows the success, not the failure', async () => {
		copyButton().click();
		await vi.waitFor(() => expect(toast.success).toHaveBeenCalledWith(m.tokens_copied()));
		expect(copied).toEqual([secret]);
		expect(toast.error).not.toHaveBeenCalled();
	});

	it('selects the secret and tells the failure when nothing can copy', async () => {
		vi.mocked(document.execCommand).mockReturnValue(false);
		copyButton().click();
		await vi.waitFor(() => expect(toast.error).toHaveBeenCalledWith(m.tokens_copy_failed()));
		expect(toast.success).not.toHaveBeenCalled();
		const box = document.querySelector<HTMLInputElement>('input[readonly]')!;
		expect(box.value).toBe(secret);
		expect([box.selectionStart, box.selectionEnd]).toEqual([0, secret.length]);
	});
});
