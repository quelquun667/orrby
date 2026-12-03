import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { ShareLink, User } from '#lib/api/types.ts';
import { DEFAULT_ACCOUNT_RULE, DEFAULT_LINK_RULE, setPasswordRules } from '#lib/auth/rules.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { RECENT_LINK_PAGES } from '#lib/sharing/recent.ts';
import AccountPassword from './AccountPassword.svelte';

/*
 * After one's own password change (owner's decision, 2026-12-02): the links
 * this account created in the last 30 days are listed to be checked; none,
 * no box.
 */

const DAY = 24 * 60 * 60 * 1000;
const ago = (ms: number) => new Date(Date.now() - ms).toISOString();

const link = (id: number, name: string, createdAt: string): ShareLink => ({
	id,
	kind: 'share',
	state: 'active',
	item: {
		id: `n${id}`,
		spaceId: 1,
		parentId: null,
		name,
		isDir: false,
		size: 1,
		mime: 'text/plain'
	},
	createdBy: { id: 1, username: 'alex' },
	createdAt,
	expiresAt: null,
	disabledAt: null,
	hasPassword: false,
	maxDownloads: null,
	downloads: 0,
	maxFiles: null,
	maxFileBytes: null,
	filesReceived: 0,
	lastReceivedAt: null,
	optionsLocked: false
});

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.user = null;
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

async function changePassword() {
	const rules = {
		accounts: DEFAULT_ACCOUNT_RULE,
		links: DEFAULT_LINK_RULE,
		flagOutsideRule: true
	};
	vi.spyOn(api.teams.passwords, 'rules').mockResolvedValue(rules);
	setPasswordRules(rules);
	session.user = { id: 1, username: 'alex', isAdmin: false, source: 'local' } as unknown as User;
	mounted.push(mount(AccountPassword, { target: document.body }));
	await settle();
	expect(document.querySelector('[data-recent-links]')).toBeNull();
	type('own-current', 'old-password-1');
	type('own-new', 'A-new-password-1');
	type('own-repeat', 'A-new-password-1');
	document
		.querySelector('form')!
		.dispatchEvent(new SubmitEvent('submit', { bubbles: true, cancelable: true }));
	await settle();
}

const box = () => document.querySelector('[data-recent-links]');

describe('the box after a password change', () => {
	it('lists only the links of the last 30 days, each leading to its row on Shared', async () => {
		vi.spyOn(api.teams.passwords, 'changeOwnPassword').mockResolvedValue();
		const list = vi.spyOn(api, 'listLinks').mockResolvedValue({
			links: [
				link(3, 'plan.txt', ago(2 * DAY)),
				link(2, 'budget.ods', ago(29 * DAY)),
				link(1, 'old.pdf', ago(31 * DAY))
			],
			cursor: null
		});
		await changePassword();
		expect(list).toHaveBeenCalledTimes(1);
		expect(box()?.textContent).toContain(m.account_links_title());
		const anchors = [...box()!.querySelectorAll('a')];
		expect(anchors.map((a) => a.textContent?.trim())).toEqual(['plan.txt', 'budget.ods']);
		expect(anchors[0].getAttribute('href')).toMatch(/\/shared#link-3$/);
		expect(anchors[0].getAttribute('aria-label')).toBe(
			m.account_links_manage({ name: 'plan.txt' })
		);
		expect(box()?.textContent).not.toContain('old.pdf');
	});

	it('says it stopped, and leads to Shared, when the list is longer than what is read', async () => {
		vi.spyOn(api.teams.passwords, 'changeOwnPassword').mockResolvedValue();
		let n = 1000;
		const list = vi
			.spyOn(api, 'listLinks')
			.mockImplementation(() =>
				Promise.resolve({ links: [link(n, `decoy-${n--}.txt`, ago(DAY))], cursor: 'more' })
			);
		await changePassword();
		expect(list).toHaveBeenCalledTimes(RECENT_LINK_PAGES);
		expect(box()?.textContent).toContain(m.account_links_more());
		const anchors = [...box()!.querySelectorAll('a')];
		expect(anchors.at(-1)?.getAttribute('href')).toMatch(/\/shared$/);
		expect(anchors.at(-1)?.textContent?.trim()).toBe(m.account_links_open());
	});

	it('does not say it when it read everything', async () => {
		vi.spyOn(api.teams.passwords, 'changeOwnPassword').mockResolvedValue();
		vi.spyOn(api, 'listLinks').mockResolvedValue({
			links: [link(3, 'plan.txt', ago(DAY))],
			cursor: null
		});
		await changePassword();
		expect(box()?.textContent).not.toContain(m.account_links_more());
	});

	it('shows nothing when no link is recent', async () => {
		vi.spyOn(api.teams.passwords, 'changeOwnPassword').mockResolvedValue();
		vi.spyOn(api, 'listLinks').mockResolvedValue({
			links: [link(1, 'old.pdf', ago(31 * DAY))],
			cursor: null
		});
		await changePassword();
		expect(document.body.textContent).toContain(m.passwords_own_done());
		expect(box()).toBeNull();
	});

	it('leads to Shared when the list cannot be read', async () => {
		vi.spyOn(api.teams.passwords, 'changeOwnPassword').mockResolvedValue();
		vi.spyOn(api, 'listLinks').mockRejectedValue(new ApiError(0, 'network', 'offline'));
		await changePassword();
		expect(box()?.textContent).toContain(m.account_links_failed());
		expect(box()?.querySelector('a')?.getAttribute('href')).toMatch(/\/shared$/);
	});

	it('does not ask for the links when the change is refused', async () => {
		vi.spyOn(api.teams.passwords, 'changeOwnPassword').mockRejectedValue(
			new ApiError(403, 'wrong_password', 'wrong')
		);
		const list = vi.spyOn(api, 'listLinks');
		await changePassword();
		expect(list).not.toHaveBeenCalled();
		expect(box()).toBeNull();
	});
});
