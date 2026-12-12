import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { mockAudit } from '#lib/api/mock-teams/audit.ts';
import type { AuditApi } from '#lib/api/teams/audit.ts';
import type { AuditEvent, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import JournalPage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/admin/journal') } }));

/*
 * Administration > Journal (#277), the retention typed in its text field:
 * a value that is not a number of days in bounds shows the error and sends
 * nothing (the field was a number input once, and the page broke on what it
 * read), a good one waits for "Save".
 */
const people = [
	{ id: 1, username: 'admin', isAdmin: true, disabled: false, source: 'local' }
] as unknown as User[];

let mounted: object[] = [];
let saves: unknown[];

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

const retention = () => document.querySelector<HTMLInputElement>('input[inputmode="numeric"]')!;
const alert = () => document.querySelector('#journal-retention-error');

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	saves = [];
	session.user = people[0] as User;
	const mock = mockAudit({
		delay: async () => {},
		now: () => Date.UTC(2026, 10, 25),
		users: () => people,
		signedIn: () => people[0],
		admin: () => people[0]
	} as never);
	for (const name of Object.keys(mock) as (keyof AuditApi)[]) {
		vi.spyOn(api.teams.audit, name).mockImplementation(((...args: never[]) => {
			if (name === 'saveSettings') saves.push(args[0]);
			return (mock[name] as (...a: never[]) => unknown)(...args);
		}) as never);
	}
	vi.spyOn(api, 'listUsers').mockResolvedValue({ users: people } as never);
	vi.spyOn(api.teams.groups, 'listTeamSpaces').mockResolvedValue({ spaces: [] } as never);
});

afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	pending.discard();
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('Journal page, the retention', () => {
	it('refuses what is not a number of days in bounds, and sends nothing', async () => {
		mounted.push(mount(JournalPage, { target: document.body }));
		await settle();
		expect(retention().value).toBe('180');
		expect(pending.count).toBe(0);
		for (const bad of ['abc', '12', '4000', '9 0', '']) {
			typeInto(retention(), bad);
			expect(pending.count).toBe(1);
			await pending.save();
			await settle();
			expect(alert()?.textContent).toBe(m.journal_retention_invalid());
			expect(retention().getAttribute('aria-invalid')).toBe('true');
			expect(document.querySelector('h1')).not.toBeNull();
		}
		expect(saves).toEqual([]);
	});

	it('waits for Save, then keeps the new value', async () => {
		mounted.push(mount(JournalPage, { target: document.body }));
		await settle();
		typeInto(retention(), ' 90 ');
		expect(pending.count).toBe(1);
		expect(saves).toEqual([]);
		await pending.save();
		await settle();
		expect(saves).toEqual([{ retentionDays: 90 }]);
		expect(retention().value).toBe('90');
		expect(alert()).toBeNull();
		expect(pending.count).toBe(0);
	});
});

describe('Journal page, backups without a passphrase', () => {
	const line = (id: number, details: AuditEvent['details']): AuditEvent => ({
		id,
		at: '2026-11-25T10:00:00Z',
		actor: { id: 1, name: 'admin' },
		action: 'backup.download',
		target: null,
		space: null,
		ip: '192.0.2.1',
		details
	});

	it('draws in the colour of a warning the line of a backup made without a passphrase, and only it', async () => {
		vi.spyOn(api.teams.audit, 'list').mockResolvedValue({
			events: [
				line(2, { bytes: 2048, protection: 'none' }),
				line(1, { bytes: 2048, protection: 'passphrase' })
			],
			nextBefore: null
		} as never);
		mounted.push(mount(JournalPage, { target: document.body }));
		await settle();
		const warned = document.querySelectorAll('[data-journal-warn]');
		expect(warned).toHaveLength(1);
		expect(warned[0].textContent).toContain(
			m.backup_no_passphrase_journal({}, { locale: 'fr' })
		);
		expect(warned[0].className).toContain('text-warning');
	});
});
