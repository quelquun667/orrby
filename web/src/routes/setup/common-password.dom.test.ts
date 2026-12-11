import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import Page from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/setup') } }));

/*
 * The list of the most used passwords lives on the server only: the wizard
 * learns that the password is one of them when it creates the server, on the
 * last step. It goes back to the account step, shows the error on the
 * password field and puts the focus in it.
 */

let instance: object | null = null;

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle(rounds = 6) {
	for (let i = 0; i < rounds; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

function type(id: string, value: string) {
	const field = document.getElementById(id) as HTMLInputElement;
	field.value = value;
	field.dispatchEvent(new Event('input', { bubbles: true }));
}

async function next() {
	document
		.querySelector('form')!
		.dispatchEvent(new SubmitEvent('submit', { cancelable: true, bubbles: true }));
	await settle();
}

describe('the setup wizard and an account password', () => {
	it('a common password refused at the end: back to the account step, error and focus on the password', async () => {
		vi.spyOn(api, 'verifySetupCode').mockResolvedValue(undefined as never);
		vi.spyOn(api, 'setupCheckup').mockResolvedValue({ findings: [] } as never);
		vi.spyOn(session, 'completeSetup').mockImplementation(() => {});
		const setup = vi
			.spyOn(api, 'setup')
			.mockRejectedValue(
				new ApiError(422, 'validation', 'Some fields are invalid.', {
					fields: { 'admin.password': 'common' }
				})
			);
		instance = mount(Page, { target: document.body });
		await settle();
		type('setup-code', 'ABCD-EFGH-JKLM');
		await next();
		document.querySelector<HTMLButtonElement>('[data-mode="new"]')!.click();
		await settle();
		type('setup-username', 'alex');
		type('setup-password', 'azertyuiop');
		await next(); // account: the browser does not know the list
		await next(); // audience
		await next(); // storage
		await next(); // summary: create
		expect(setup).toHaveBeenCalledTimes(1);

		const password = document.getElementById('setup-password') as HTMLInputElement | null;
		expect(password).not.toBeNull();
		expect(password!.getAttribute('aria-invalid')).toBe('true');
		expect(document.body.textContent).toContain(m.err_password_common());
		expect(document.activeElement).toBe(password);
	});

	it('a password that holds the username is refused on the account step, before any request', async () => {
		vi.spyOn(api, 'verifySetupCode').mockResolvedValue(undefined as never);
		const setup = vi.spyOn(api, 'setup');
		instance = mount(Page, { target: document.body });
		await settle();
		type('setup-code', 'ABCD-EFGH-JKLM');
		await next();
		document.querySelector<HTMLButtonElement>('[data-mode="new"]')!.click();
		await settle();
		type('setup-username', 'alex');
		type('setup-password', 'Alex-in-the-orchard');
		await next();
		expect(document.getElementById('setup-password')?.getAttribute('aria-invalid')).toBe('true');
		expect(document.body.textContent).toContain(m.err_password_has_username());
		type('setup-password', 'abababababab');
		await next();
		expect(document.body.textContent).toContain(m.err_password_repetitive({ min: 5 }));
		expect(setup).not.toHaveBeenCalled();
	});
});
