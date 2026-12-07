import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AddonAccess, AddonAccessPreview, AdminAddon } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import { PREVIEW_DELAY_MS } from './AddonAccessBlock.svelte';
import Host from './AddonAccessHost.test-host.svelte';

/*
 * "Who can use it" on a card (#78), mounted for real over spies on the
 * client: the two choices, the search field and its keyboard, the count read
 * by `preview` a moment after the last change, and the two warnings.
 */
let instance: object | null = null;

const everyone: AddonAccess = { everyone: true, users: [], groups: [], people: 5 };

function addon(access: AddonAccess): AdminAddon {
	return {
		id: 'notes',
		nameKey: 'addon_notes_name',
		descriptionKey: 'addon_notes_description',
		version: '1.0.0',
		state: 'added',
		lastError: null,
		idleCost: { memoryBytes: 0, tasks: 0 },
		needsTools: false,
		addedAt: '2026-12-01T10:00:00Z',
		audience: 'people',
		access
	};
}

const compta = { kind: 'group' as const, id: 2, name: 'Compta' };
const sam = { kind: 'user' as const, id: 4, name: 'sam' };

let preview: ReturnType<typeof vi.spyOn>;
let principals: ReturnType<typeof vi.spyOn>;

beforeEach(() => {
	vi.useFakeTimers();
	overwriteGetLocale(() => 'fr');
	preview = vi
		.spyOn(api, 'previewAddonAccess')
		.mockResolvedValue({ people: 1, includesYou: false } as AddonAccessPreview);
	principals = vi.spyOn(api.teams.access, 'principals').mockResolvedValue({
		principals: [compta, sam]
	});
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

function open(access: AddonAccess) {
	instance = mount(Host, { target: document.body, props: { addon: addon(access) } });
	flushSync();
}

async function wait(ms: number) {
	await vi.advanceTimersByTimeAsync(ms);
	flushSync();
}

const radios = () => [...document.querySelectorAll<HTMLInputElement>('input[type="radio"]')];
const field = () => document.querySelector<HTMLInputElement>('input[role="combobox"]')!;
const text = () => document.body.textContent!.replace(/\s+/g, ' ');
const options = () => [...document.querySelectorAll<HTMLElement>('[role="option"]')];
const chips = () => [...document.querySelectorAll<HTMLElement>('[data-entry]')];

function type(value: string) {
	const input = field();
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

function press(key: string): KeyboardEvent {
	const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
	(document.activeElement ?? document.body).dispatchEvent(event);
	flushSync();
	return event;
}

async function choose() {
	radios()[1].click();
	flushSync();
	field().focus();
	await wait(0);
}

describe('the block of who can use a component', () => {
	it('says Everyone for a component with no rule: no list, no count, no warning', () => {
		open(everyone);
		expect(radios().map((r) => r.checked)).toEqual([true, false]);
		expect(text()).toContain(m.addons_access_title());
		expect(text()).toContain(m.addons_access_choice_chosen());
		expect(field()).toBeNull();
		expect(document.querySelector('[data-warning]')).toBeNull();
		expect(document.querySelector('[data-people]')).toBeNull();
		expect(preview).not.toHaveBeenCalled();
	});

	it('says nobody can use it, once, when "chosen" has no entry, without a call', async () => {
		open(everyone);
		radios()[1].click();
		flushSync();
		await wait(PREVIEW_DELAY_MS + 50);
		expect(document.querySelector('[data-warning="nobody"]')?.textContent).toContain(
			m.addons_access_nobody()
		);
		// An empty list says it once: "you are not in it" would repeat it (W-5).
		expect(document.querySelector('[data-warning="outside"]')).toBeNull();
		expect(preview).not.toHaveBeenCalled();
	});

	it('adds a group found by name, and reads the count once, a moment after the last change', async () => {
		open(everyone);
		await choose();
		type('Com');
		await wait(300);
		expect(principals).toHaveBeenLastCalledWith('Com');
		expect(options().map((o) => o.textContent?.trim())).toEqual(['Groupe Compta', 'sam']);

		press('ArrowDown');
		press('Enter');
		expect(chips().map((c) => c.textContent?.replace(/\s+/g, ' ').trim())).toEqual([
			'Groupe Compta'
		]);
		await wait(PREVIEW_DELAY_MS - 1);
		expect(preview).not.toHaveBeenCalled();
		await wait(1);
		expect(preview).toHaveBeenCalledTimes(1);
		expect(preview).toHaveBeenCalledWith('notes', { everyone: false, users: [], groups: [2] });
		expect(document.querySelector('[data-people]')?.textContent?.trim()).toBe(
			m.addons_access_count({ count: 1 })
		);
	});

	it('warns that you are left out only when the preview says so', async () => {
		preview.mockResolvedValueOnce({ people: 1, includesYou: false });
		open(everyone);
		await choose();
		type('Com');
		await wait(300);
		press('ArrowDown');
		press('Enter');
		await wait(PREVIEW_DELAY_MS);
		expect(document.querySelector('[data-warning="outside"]')?.textContent).toContain(
			m.addons_access_not_you()
		);

		// Another change, this time the preview includes you: the warning goes.
		preview.mockResolvedValueOnce({ people: 3, includesYou: true });
		type('sa');
		await wait(300);
		press('ArrowDown');
		press('Enter');
		await wait(PREVIEW_DELAY_MS);
		expect(document.querySelector('[data-warning="outside"]')).toBeNull();
		expect(document.querySelector('[data-people]')?.textContent?.trim()).toBe(
			m.addons_access_count({ count: 3 })
		);
	});

	it('keeps the answer of the last draft when an older one comes later', async () => {
		const answers: ((value: AddonAccessPreview) => void)[] = [];
		preview.mockImplementation(
			() => new Promise<AddonAccessPreview>((resolve) => answers.push(resolve))
		);
		open(everyone);
		await choose();
		type('Com');
		await wait(300);
		press('ArrowDown');
		press('Enter');
		await wait(PREVIEW_DELAY_MS);
		type('sa');
		await wait(300);
		press('ArrowDown');
		press('Enter');
		await wait(PREVIEW_DELAY_MS);
		expect(answers).toHaveLength(2);
		answers[1]({ people: 2, includesYou: true });
		await wait(0);
		answers[0]({ people: 9, includesYou: false });
		await wait(0);
		expect(document.querySelector('[data-people]')?.textContent?.trim()).toBe(
			m.addons_access_count({ count: 2 })
		);
		expect(document.querySelector('[data-warning="outside"]')).toBeNull();
	});

	it('marks a directory group that went missing and a disabled account, and counts what is stored without a call', () => {
		open({
			everyone: false,
			users: [{ id: 4, name: 'sam', disabled: true }],
			groups: [
				{
					id: 2,
					name: 'Compta',
					source: 'ldap',
					directoryMissingSince: '2026-12-05T08:00:00Z'
				}
			],
			people: 0
		});
		const [group, user] = chips();
		expect(group.textContent).toContain(m.addons_access_missing());
		expect(user.textContent).toContain(m.admin_disabled());
		// People 0 stored: the warning is there with no preview.
		expect(document.querySelector('[data-warning="nobody"]')).not.toBeNull();
		expect(preview).not.toHaveBeenCalled();
	});

	it('disables the field and says so at 200 entries', () => {
		const groups = Array.from({ length: 200 }, (_, i) => ({
			id: i + 1,
			name: `G${i + 1}`,
			source: 'local' as const
		}));
		open({ everyone: false, users: [], groups, people: 10 });
		expect(field().disabled).toBe(true);
		expect(text()).toContain(m.addons_access_limit());
	});
});

describe('the keyboard and the focus of the search field', () => {
	it('moves over the results with the arrows, picks with Enter, and keeps the focus in the field', async () => {
		open(everyone);
		await choose();
		type('o');
		await wait(300);
		expect(field().getAttribute('aria-expanded')).toBe('true');
		press('ArrowDown');
		press('ArrowDown');
		expect(field().getAttribute('aria-activedescendant')).toBe(options()[1].id);
		press('ArrowUp');
		expect(options()[0].getAttribute('aria-selected')).toBe('true');
		press('ArrowDown');
		press('Enter');
		expect(chips().map((c) => c.dataset.entry)).toEqual(['user']);
		expect(document.activeElement).toBe(field());
		expect(field().value).toBe('');
		expect(options()).toHaveLength(0);
	});

	it('closes the list with Escape, keeps the focus in the field, and the key does not reach the page', async () => {
		open(everyone);
		await choose();
		type('o');
		await wait(300);
		expect(options().length).toBeGreaterThan(0);
		const reached = vi.fn();
		document.addEventListener('keydown', reached);
		const event = press('Escape');
		document.removeEventListener('keydown', reached);
		expect(options()).toHaveLength(0);
		expect(event.defaultPrevented).toBe(true);
		expect(reached).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(field());
	});

	it('lets Escape through when the list is already closed', async () => {
		open(everyone);
		await choose();
		const reached = vi.fn();
		document.addEventListener('keydown', reached);
		field().focus();
		press('Escape');
		press('Escape');
		document.removeEventListener('keydown', reached);
		expect(reached).toHaveBeenCalled();
	});

	it('never traps Tab: the key is left alone and leaving the field closes the list', async () => {
		open(everyone);
		await choose();
		type('o');
		await wait(300);
		expect(press('Tab').defaultPrevented).toBe(false);
		field().blur();
		flushSync();
		expect(options()).toHaveLength(0);
		expect(document.activeElement).not.toBe(field());
	});

	it('gives the focus back to the field when a chosen group or person is removed', async () => {
		open({
			everyone: false,
			users: [{ id: 4, name: 'sam', disabled: false }],
			groups: [{ id: 2, name: 'Compta', source: 'local' }],
			people: 2
		});
		const remove = document.querySelector<HTMLButtonElement>(
			`button[aria-label="${m.addons_access_remove_named({ name: 'sam' })}"]`
		)!;
		remove.focus();
		remove.click();
		flushSync();
		expect(chips().map((c) => c.dataset.entry)).toEqual(['group']);
		expect(document.activeElement).toBe(field());
	});
});

/** Picks the first group of the search, as a person does. */
async function pickCompta() {
	type('Com');
	await wait(300);
	press('ArrowDown');
	press('Enter');
}

describe('a draft keeps what the person did', () => {
	it('gives the entries back when "Everyone" is chosen and then "Chosen" again (W-4)', async () => {
		open(everyone);
		await choose();
		await pickCompta();
		expect(chips()).toHaveLength(1);

		// "Everyone" equals what is stored: the page drops the draft, the block keeps the entries.
		radios()[0].click();
		flushSync();
		expect(radios().map((r) => r.checked)).toEqual([true, false]);
		radios()[1].click();
		flushSync();
		expect(chips().map((c) => c.textContent?.replace(/\s+/g, ' ').trim())).toEqual([
			'Groupe Compta'
		]);
	});
});

describe('the count of a draft', () => {
	it('shows "..." from each change until the answer, never the count of the older draft (W-5)', async () => {
		const answers: ((value: AddonAccessPreview) => void)[] = [];
		preview.mockImplementation(
			() => new Promise<AddonAccessPreview>((resolve) => answers.push(resolve))
		);
		open(everyone);
		await choose();
		await pickCompta();
		await wait(PREVIEW_DELAY_MS);
		expect(document.querySelector('[data-counting]')?.textContent).toBe('…');
		answers[0]({ people: 1, includesYou: true });
		await wait(0);
		expect(document.querySelector('[data-counting]')).toBeNull();
		expect(document.querySelector('[data-people]')?.textContent?.trim()).toBe(
			m.addons_access_count({ count: 1 })
		);

		// The next change: the old count is gone at once, not 300 ms and an answer later.
		type('sa');
		await wait(300);
		press('ArrowDown');
		press('Enter');
		expect(document.querySelector('[data-people]')).toBeNull();
		expect(document.querySelector('[data-counting]')?.textContent).toBe('…');
	});

	it('leaves the count out, without waiting for it, when it cannot be read', async () => {
		preview.mockRejectedValue(new Error('down'));
		open(everyone);
		await choose();
		await pickCompta();
		await wait(PREVIEW_DELAY_MS + 10);
		expect(document.querySelector('[data-counting]')).toBeNull();
		expect(document.querySelector('[data-people]')).toBeNull();
	});
});

describe('the search field and the list it controls', () => {
	it('points aria-controls at the list only while the list is there (W-9)', async () => {
		open(everyone);
		await choose();
		type('o');
		await wait(300);
		const list = document.querySelector('[role="listbox"]')!;
		expect(field().getAttribute('aria-controls')).toBe(list.id);

		principals.mockResolvedValue({ principals: [] });
		type('zzz');
		await wait(300);
		expect(document.querySelector('[role="listbox"]')).toBeNull();
		expect(field().getAttribute('aria-controls')).toBeNull();
	});
});

describe('a rule that could not be read (D-1)', () => {
	it('says so and offers to read again, with no list to change', () => {
		const onreload = vi.fn();
		instance = mount(Host, {
			target: document.body,
			props: { addon: { ...addon(everyone), access: null }, onreload }
		});
		flushSync();
		expect(text()).toContain(m.addons_access_unreadable());
		expect(radios()).toHaveLength(0);
		expect(field()).toBeNull();
		const retry = [...document.querySelectorAll<HTMLButtonElement>('button')].find(
			(b) => b.textContent?.trim() === m.action_retry()
		)!;
		retry.click();
		flushSync();
		expect(onreload).toHaveBeenCalledTimes(1);
		expect(preview).not.toHaveBeenCalled();
	});
});
