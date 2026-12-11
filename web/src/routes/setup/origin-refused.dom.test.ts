import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Page from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/setup') } }));

/*
 * #90: behind a reverse proxy that does not pass the Host header, without
 * ORRBY_BASE_URL, the server refuses the setup's requests as cross-origin
 * (403 `forbidden`). The wizard says so in words, with the page's address,
 * on the code screen and at the final send.
 */

const refused = () =>
	new ApiError(403, 'forbidden', 'Cross-origin request refused.', {
		details: { reason: 'cross_origin' }
	});
const help =
	'https://github.com/quelquun667/orrby/blob/main/docs/installation.md#nginx-proxy-manager';

let instance: object | null = null;

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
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

describe('a setup request refused as cross-origin', () => {
	it('on the code screen: says the address of the page is not the one the server receives', async () => {
		vi.spyOn(api, 'verifySetupCode').mockRejectedValue(refused());
		instance = mount(Page, { target: document.body });
		await settle();
		type('setup-code', 'ABCD-EFGH-JKLM');
		await next();
		expect(document.getElementById('setup-code-problem')?.textContent?.trim()).toBe(
			m.err_origin_refused_setup({ address: location.origin, help })
		);
	});

	it('in French: the request is refused, not a connection, and the page says where to read on', async () => {
		overwriteGetLocale(() => 'fr');
		vi.spyOn(api, 'verifySetupCode').mockRejectedValue(refused());
		instance = mount(Page, { target: document.body });
		await settle();
		type('setup-code', 'ABCD-EFGH-JKLM');
		await next();
		const text = document.getElementById('setup-code-problem')?.textContent?.trim() ?? '';
		expect(text).toContain('Orrby a refusé la demande');
		expect(text).not.toContain('la connexion');
		expect(text).toContain('redémarrez Orrby');
		expect(text).toContain(help);
	});

	it('a 403 forbidden with another reason is not read as this refusal', async () => {
		vi.spyOn(api, 'verifySetupCode').mockRejectedValue(
			new ApiError(403, 'forbidden', 'No.', { details: { reason: 'something_else' } })
		);
		instance = mount(Page, { target: document.body });
		await settle();
		type('setup-code', 'ABCD-EFGH-JKLM');
		await next();
		expect(document.getElementById('setup-code-problem')?.textContent ?? '').not.toContain(
			'ORRBY_BASE_URL'
		);
	});

	it('at the final send: the same words, not the general error', async () => {
		vi.spyOn(api, 'verifySetupCode').mockResolvedValue(undefined as never);
		vi.spyOn(api, 'setupCheckup').mockResolvedValue({ findings: [] } as never);
		vi.spyOn(session, 'completeSetup').mockImplementation(() => {});
		const setup = vi.spyOn(api, 'setup').mockRejectedValue(refused());
		instance = mount(Page, { target: document.body });
		await settle();
		type('setup-code', 'ABCD-EFGH-JKLM');
		await next();
		document.querySelector<HTMLButtonElement>('[data-mode="new"]')!.click();
		await settle();
		type('setup-username', 'alex');
		type('setup-password', 'Lantern-Orchard-47');
		await next(); // account
		await next(); // audience
		await next(); // storage
		await next(); // summary: create
		expect(setup).toHaveBeenCalledTimes(1);
		const text = document.body.textContent ?? '';
		expect(text).toContain(m.err_origin_refused_setup({ address: location.origin, help }));
		expect(text).not.toContain(m.err_generic());
	});
});
