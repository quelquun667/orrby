import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AdminPasswordRules } from '#lib/api/types.ts';
import LeaveGuard from '#lib/forms/LeaveGuard.svelte';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import SecurityPage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/admin/security') } }));

/*
 * Administration > Security (#298): the page registers the password rules
 * with the Save bar, so it has to render that bar. The end-to-end run of
 * v0.6 found a typed length that never saved because it did not.
 */
const initial: AdminPasswordRules = {
	accounts: { minLength: 10, minKinds: 0, upper: true, lower: true, digit: true, special: false },
	links: { minLength: 8, minKinds: 0, upper: true, lower: true, digit: true, special: true },
	flagOutsideRule: true,
	followDirectory: false,
	directory: { minLength: 14, complex: true, readAt: '2026-11-26T08:30:00Z' },
	directoryAvailable: true
};
let served: AdminPasswordRules;

let mounted: object[] = [];
let saved: unknown[];

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

function typeInto(input: HTMLInputElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

const length = () => document.querySelector<HTMLInputElement>('#passwords-accounts-min')!;
const bar = () => document.querySelector('[data-slot="save-bar"]');
const button = (label: string) =>
	[...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);

beforeEach(() => {
	overwriteGetLocale(() => 'en');
	saved = [];
	served = structuredClone(initial);
	vi.spyOn(api.teams.passwords, 'adminRules').mockImplementation(async () =>
		structuredClone(served)
	);
	vi.spyOn(api.teams.passwords, 'saveRules').mockImplementation(async (patch) => {
		saved.push(structuredClone(patch));
		return { ...structuredClone(served), ...(patch as AdminPasswordRules) };
	});
	vi.spyOn(api.teams.tokens, 'listAll').mockResolvedValue({ tokens: [] } as never);
});

afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	pending.settleWaiting(false);
	pending.discard();
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const follow = () => document.querySelector<HTMLElement>('[aria-labelledby="passwords-follow"]')!;
const kinds = (name: string) =>
	document.querySelector<HTMLSelectElement>(`#passwords-${name}-kinds`)!;

describe('Security page, the directory rule and the least number of kinds (#307)', () => {
	it('sends the number of kinds picked, with the Save bar', async () => {
		mounted.push(mount(SecurityPage, { target: document.body }));
		await settle();
		kinds('accounts').value = '3';
		kinds('accounts').dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		expect(bar()).not.toBeNull();
		button(m.action_save())!.click();
		await settle();
		expect((saved[0] as AdminPasswordRules).accounts.minKinds).toBe(3);
		expect((saved[0] as AdminPasswordRules).followDirectory).toBe(false);
	});

	it('shows the rule read and its date, and follows it only after Save', async () => {
		mounted.push(mount(SecurityPage, { target: document.body }));
		await settle();
		expect(follow().getAttribute('aria-checked')).toBe('false');
		expect(follow().hasAttribute('disabled')).toBe(false);
		expect(document.querySelector('[data-follow-read]')!.textContent).toContain('14');
		expect(document.querySelector('[data-follow-read]')!.textContent).toContain(
			'3 kinds out of 4'
		);
		expect(length().disabled).toBe(false);
		expect(bar()).toBeNull();

		follow().click();
		await settle();
		// The rule shown is the directory's, read-only, 3 kinds out of 4.
		expect(length().disabled).toBe(true);
		expect(length().value).toBe('14');
		expect(kinds('accounts').disabled).toBe(true);
		expect(kinds('accounts').value).toBe('3');
		expect(document.querySelector('[data-rule="accounts"] [data-rule-locked]')).not.toBeNull();
		// The links' rule is never locked.
		expect(document.querySelector<HTMLInputElement>('#passwords-links-min')!.disabled).toBe(
			false
		);
		expect(kinds('links').disabled).toBe(false);
		expect(saved).toEqual([]);
		button(m.action_save())!.click();
		await settle();
		expect((saved[0] as AdminPasswordRules).followDirectory).toBe(true);
	});

	it('puts the saved rule back when the case is ticked then unticked', async () => {
		mounted.push(mount(SecurityPage, { target: document.body }));
		await settle();
		follow().click();
		await settle();
		follow().click();
		await settle();
		expect(length().value).toBe('10');
		expect(kinds('accounts').value).toBe('0');
		expect(length().disabled).toBe(false);
		expect(bar()).toBeNull();
	});

	it('greys the case without a directory component, and says why', async () => {
		served = { ...structuredClone(initial), directory: null, directoryAvailable: false };
		mounted.push(mount(SecurityPage, { target: document.body }));
		await settle();
		expect(follow().hasAttribute('disabled')).toBe(true);
		expect(document.querySelector('[data-follow-unavailable]')!.textContent).toBe(
			m.passwords_follow_unavailable()
		);
		expect(document.querySelector('[data-follow-read]')).toBeNull();
	});

	it('says no rule was read yet when the directory is there but silent', async () => {
		served = { ...structuredClone(initial), directory: null };
		mounted.push(mount(SecurityPage, { target: document.body }));
		await settle();
		expect(document.querySelector('[data-follow-read]')!.textContent).toBe(
			m.passwords_follow_unread()
		);
	});

	it('keeps the case enabled to untick it when the directory went away', async () => {
		served = { ...structuredClone(initial), followDirectory: true, directoryAvailable: false };
		mounted.push(mount(SecurityPage, { target: document.body }));
		await settle();
		expect(follow().getAttribute('aria-checked')).toBe('true');
		expect(follow().hasAttribute('disabled')).toBe(false);
		expect(length().disabled).toBe(true);
	});

	it('keeps the last rule applied when a followed rule is unticked, and says so', async () => {
		served = {
			...structuredClone(initial),
			accounts: {
				minLength: 14,
				minKinds: 3,
				upper: false,
				lower: false,
				digit: false,
				special: false
			},
			followDirectory: true
		};
		mounted.push(mount(SecurityPage, { target: document.body }));
		await settle();
		expect(document.querySelector('#passwords-follow-hint')!.textContent).toContain(
			'last rule applied is kept'
		);
		follow().click();
		await settle();
		expect(length().disabled).toBe(false);
		expect(length().value).toBe('14');
		expect(kinds('accounts').value).toBe('3');
	});
});

describe('Security page, the password rules and the Save bar', () => {
	it('shows the bar once a length is typed, and "Save" sends the rule', async () => {
		mounted.push(mount(SecurityPage, { target: document.body }));
		await settle();
		expect(bar()).toBeNull();

		typeInto(length(), '12');
		await settle();
		expect(bar()).not.toBeNull();
		expect(saved).toEqual([]);

		button(m.action_save())!.click();
		await settle();
		expect(saved).toHaveLength(1);
		expect((saved[0] as AdminPasswordRules).accounts.minLength).toBe(12);
	});

	it('opens the window with 3 buttons when leaving with a change', async () => {
		mounted.push(mount(SecurityPage, { target: document.body }));
		mounted.push(mount(LeaveGuard, { target: document.body }));
		await settle();
		typeInto(length(), '12');
		await settle();

		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		flushSync();
		await vi.waitFor(() => expect(document.querySelector('[role="dialog"]')).not.toBeNull());
		const labels = [...document.querySelectorAll('[role="dialog"] button')].map((b) =>
			b.textContent?.trim()
		);
		expect(labels).toEqual([m.leave_stay(), m.leave_discard(), m.leave_save()]);
		expect(leave).not.toHaveBeenCalled();
	});
});

describe('Security page, the Save bar after ticking the directory rule (#306)', () => {
	it('counts one change when the case is ticked', async () => {
		mounted.push(mount(SecurityPage, { target: document.body }));
		await settle();
		follow().click();
		await settle();
		expect(pending.count).toBe(1);
		follow().click();
		await settle();
		expect(pending.count).toBe(0);
	});
});
