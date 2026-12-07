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
 * The setup code is good for an hour: past that, the server prints a new one
 * and answers 403 `setup_code_expired`. The wizard goes back to the code
 * screen and says so, and keeps the answers already given, as after a restart.
 */

const expired = () =>
	new ApiError(
		403,
		'setup_code_expired',
		'The setup code has expired. Orrby printed a new one in its logs.'
	);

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

async function enterCode(code: string) {
	type('setup-code', code);
	await next();
	document.querySelector<HTMLButtonElement>('[data-mode="new"]')!.click();
	await settle();
}

describe('an expired setup code', () => {
	it('on the code screen: says the code expired', async () => {
		vi.spyOn(api, 'verifySetupCode').mockRejectedValue(expired());
		instance = mount(Page, { target: document.body });
		await settle();
		type('setup-code', 'ABCD-EFGH-JKLM');
		await next();
		expect(document.getElementById('setup-code-problem')?.textContent).toContain(
			m.setup_code_expired()
		);
		expect(document.querySelector('[data-mode="new"]')).toBeNull();
	});

	it('in mid-wizard: back to the code screen with the expiry line, the answers kept', async () => {
		vi.spyOn(api, 'verifySetupCode').mockResolvedValue(undefined as never);
		vi.spyOn(api, 'setupCheckup').mockResolvedValue({ findings: [] } as never);
		vi.spyOn(session, 'completeSetup').mockImplementation(() => {});
		const setup = vi
			.spyOn(api, 'setup')
			.mockRejectedValueOnce(expired())
			.mockResolvedValue({ user: { id: 1, username: 'alex' } } as never);
		instance = mount(Page, { target: document.body });
		await settle();
		await enterCode('ABCD-EFGH-JKLM');
		type('setup-username', 'alex');
		type('setup-password', 'Lantern-Orchard-47');
		await next(); // account
		await next(); // audience
		await next(); // storage
		await next(); // summary: create
		expect(setup).toHaveBeenCalledTimes(1);

		const problem = document.getElementById('setup-code-problem');
		expect(problem?.textContent).toContain(m.setup_code_expired());
		expect(problem?.textContent?.trim()).toBe(m.setup_code_expired_kept());
		expect((document.getElementById('setup-code') as HTMLInputElement).value).toBe('');

		await enterCode('MNPQ-RSTU-VWXY');
		await next(); // still on the summary: create again
		expect(setup).toHaveBeenCalledTimes(2);
		expect(setup.mock.calls[1][0]).toContain('MNPQ');
		expect(setup.mock.calls[1][1]).toMatchObject({
			admin: { username: 'alex', password: 'Lantern-Orchard-47' }
		});
	});
});
