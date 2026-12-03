import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { mockGroups } from '#lib/api/mock-teams/groups.ts';
import type { GroupsApi } from '#lib/api/teams/groups.ts';
import type { User } from '#lib/api/types.ts';
import { GB } from '#lib/admin/quotas.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import GroupsPage from './+page.svelte';
import SpacesPage from '../spaces/+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/admin/groups') } }));

/*
 * The quota of a group and of a team space, edited in their pages (v0.6,
 * #274): the field changes the draft only, "Save" sends it with the row's
 * other changes, a size that does not read shows its message, and a team
 * space never offers "No limit".
 */
const people = [
	{ id: 1, username: 'admin', isAdmin: true, disabled: false, source: 'local' },
	{ id: 2, username: 'alex', isAdmin: false, disabled: false, source: 'local' }
] as unknown as User[];

let mounted: object[] = [];
let sent: { name: string; args: unknown[] }[];

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	sent = [];
	session.user = people[0] as User;
	const mock = mockGroups({
		delay: async () => {},
		now: () => Date.UTC(2026, 10, 25),
		users: () => people,
		signedIn: () => people[0],
		admin: () => people[0]
	});
	for (const name of Object.keys(mock) as (keyof GroupsApi)[]) {
		vi.spyOn(api.teams.groups, name).mockImplementation(((...args: never[]) => {
			if (!/^(list|get)/.test(name)) sent.push({ name, args });
			return (mock[name] as (...a: never[]) => Promise<unknown>)(...args);
		}) as never);
	}
	vi.spyOn(api, 'listUsers').mockResolvedValue({ users: people } as never);
});

afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	pending.discard();
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

function choose(select: HTMLSelectElement, value: string) {
	select.value = value;
	select.dispatchEvent(new Event('change', { bubbles: true }));
	flushSync();
}

function typeInto(input: HTMLInputElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

const field = <T extends HTMLElement>(id: string) => document.querySelector<T>(`#${id}`)!;

describe('the quota of a group', () => {
	async function openGroup() {
		mounted.push(mount(GroupsPage, { target: document.body }));
		await settle();
		document.querySelector<HTMLButtonElement>('[aria-controls="group-panel-g1"]')!.click();
		await settle();
	}

	it('waits for Save, then sends the limit typed with a comma', async () => {
		await openGroup();
		const choice = field<HTMLSelectElement>('group-quota-g1-choice');
		expect([...choice.options].map((o) => o.value)).toEqual(['inherit', 'limit', 'unlimited']);
		choose(choice, 'limit');
		typeInto(field<HTMLInputElement>('group-quota-g1-gb'), '2,5');
		typeInto(field<HTMLInputElement>('group-quota-g1-alert'), '80');
		choose(field<HTMLSelectElement>('group-quota-g1-mode'), 'warn');
		await settle();
		expect(pending.count).toBe(1);
		expect(sent).toEqual([]);

		await pending.save();
		await settle();
		expect(sent).toEqual([
			{
				name: 'updateGroup',
				args: [
					1,
					{
						quota: {
							bytes: 2.5 * GB,
							unlimited: false,
							alertPercent: 80,
							fullMode: 'warn'
						}
					}
				]
			}
		]);
		expect(pending.count).toBe(0);
		// Read again after the save, the field shows it in French.
		expect(field<HTMLInputElement>('group-quota-g1-gb').value).toBe('2,5');
	});

	it('shows the message of a size that does not read', async () => {
		await openGroup();
		choose(field<HTMLSelectElement>('group-quota-g1-choice'), 'limit');
		const gb = field<HTMLInputElement>('group-quota-g1-gb');
		typeInto(gb, 'abc');
		await settle();
		expect(gb.getAttribute('aria-invalid')).toBe('true');
		expect(document.querySelector('#group-quota-g1-error')?.textContent).toBe(
			m.quotas_bytes_invalid()
		);
		typeInto(gb, '3');
		await settle();
		expect(document.querySelector('#group-quota-g1-error')).toBeNull();
	});

	it('drops the quota typed with "Discard"', async () => {
		await openGroup();
		choose(field<HTMLSelectElement>('group-quota-g1-choice'), 'unlimited');
		await settle();
		expect(pending.count).toBe(1);
		pending.discard();
		await settle();
		expect(pending.count).toBe(0);
		expect(field<HTMLSelectElement>('group-quota-g1-choice').value).toBe('inherit');
		expect(sent).toEqual([]);
	});
});

describe('the quota of a team space', () => {
	it('never offers "No limit", and sends the limit on Save', async () => {
		mounted.push(mount(SpacesPage, { target: document.body }));
		await settle();
		const choice = document.querySelector<HTMLSelectElement>('select[id$="-choice"]')!;
		const prefix = choice.id.replace(/-choice$/, '');
		expect([...choice.options].map((o) => o.value)).toEqual(['inherit', 'limit']);
		choose(choice, 'limit');
		typeInto(field<HTMLInputElement>(`${prefix}-gb`), '50');
		await settle();
		expect(pending.count).toBe(1);
		expect(sent).toEqual([]);

		await pending.save();
		await settle();
		expect(sent).toHaveLength(1);
		expect(sent[0].name).toBe('updateTeamSpace');
		expect(sent[0].args[1]).toEqual({
			quota: { bytes: 50 * GB, unlimited: false, alertPercent: null, fullMode: null }
		});
	});
});
