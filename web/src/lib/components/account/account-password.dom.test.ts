import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { PasswordRules, User } from '#lib/api/types.ts';
import { kindsInWords, passwordHint } from '#lib/auth/kinds.ts';
import { DEFAULT_ACCOUNT_RULE, DEFAULT_LINK_RULE, setPasswordRules } from '#lib/auth/rules.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import AccountPassword from './AccountPassword.svelte';

// Adapted (account password rule): the help of an account password ends with the
// sentence about the username and the different characters.
const account = (rule: string) => `${rule} ${m.passwords_hint_account({ min: 5 })}`;

/* Account, the password section (#275): the help follows the rule, the notice stands out. */

const hard: PasswordRules = {
	accounts: { minLength: 12, minKinds: 0, upper: true, lower: true, digit: true, special: true },
	links: DEFAULT_LINK_RULE,
	flagOutsideRule: true
};
const defaults: PasswordRules = {
	accounts: DEFAULT_ACCOUNT_RULE,
	links: DEFAULT_LINK_RULE,
	flagOutsideRule: true
};

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.user = null;
	setPasswordRules(defaults);
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 4; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

async function open(rules: PasswordRules, asked = false) {
	// loadPasswordRules reads once per page: the rule is set as that read would.
	vi.spyOn(api.teams.passwords, 'rules').mockResolvedValue(rules);
	setPasswordRules(rules);
	session.user = {
		id: 1,
		username: 'sam',
		isAdmin: false,
		source: 'local',
		passwordChangeAsked: asked
	} as unknown as User;
	mounted.push(mount(AccountPassword, { target: document.body }));
	await settle();
}

const hintText = () => document.getElementById('own-new-hint')?.textContent?.trim() ?? '';

function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

describe('the help under the new password', () => {
	it('keeps the long sentence for the default rule of accounts', async () => {
		await open(defaults);
		expect(hintText()).toBe(passwordHint(DEFAULT_ACCOUNT_RULE));
		expect(hintText()).toBe(account(m.setup_password_hint({ min: 10 })));
	});

	it('gives the length and the kinds of a hardened rule, without the long sentence', async () => {
		await open(hard);
		const all = kindsInWords(['upper', 'lower', 'digit', 'special']);
		expect(hintText()).toBe(account(m.passwords_hint_kinds({ min: 12, kinds: all })));
		expect(hintText()).not.toContain(m.setup_password_hint({ min: 12 }).split('. ')[1]);
	});

	it('says what is missing when the rule refuses the password', async () => {
		await open(hard);
		type('own-current', 'old password value');
		type('own-new', 'lagonbleudemain');
		type('own-repeat', 'lagonbleudemain');
		document
			.querySelector('form')!
			.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
		await settle();
		expect(document.body.textContent).toContain(
			m.share_err_password_missing({ kinds: kindsInWords(['upper', 'digit', 'special']) })
		);
	});
});

describe('the notice of a requested change', () => {
	it('is a warning with an icon', async () => {
		await open(defaults, true);
		const notice = document.querySelector<HTMLElement>('[data-asked]')!;
		expect(notice.getAttribute('role')).toBe('status');
		expect(notice.className).toContain('bg-warning-soft');
		expect(notice.querySelector('svg')).not.toBeNull();
		expect(notice.textContent).toContain(m.passwords_own_asked());
	});

	it('is not shown when no change was asked', async () => {
		await open(defaults, false);
		expect(document.querySelector('[data-asked]')).toBeNull();
	});
});
