import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import { api } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api, ApplyAddonsRequest, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import Host from './ComponentPageHost.test-host.svelte';

/*
 * A refusal that empties the list must still keep the person on the page of a
 * component (1.13.1). The server says 409 `changed` (the component was added
 * again elsewhere) or `no_data` (its data was erased elsewhere): the page reads
 * the list again, the erase it had chosen is gone, and the count falls to 0.
 * Leaving while the save runs, and "Save and leave", used to read that 0 as
 * "all saved" and went on: the message was never seen.
 */
let instance: object | null = null;
let mock: Api;
let open: () => void = () => {};

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

const card = (id: string) => document.querySelector<HTMLElement>(`[data-addon="${id}"]`);
const cardButton = (id: string) =>
	card(id)!.querySelector<HTMLButtonElement>('button[data-addon-action]')!;
const saveBar = () => document.querySelector<HTMLElement>('[data-slot="save-bar"]');
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const refusal = () => document.querySelector<HTMLElement>('[data-failure]');
const submit = () => document.querySelector<HTMLButtonElement>('button[type="submit"]')!;
const buttonOf = (root: ParentNode, label: string) =>
	[...root.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);

async function click(button: HTMLElement | null | undefined) {
	expect(button).toBeTruthy();
	button!.click();
	await settle();
}

function typeInto(input: HTMLInputElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

function navigate(path: string) {
	const callback = vi.mocked(beforeNavigate).mock.calls.at(-1)?.[0];
	if (!callback) throw new Error('the guard did not register');
	const cancel = vi.fn();
	callback({
		type: 'link',
		from: { url: new URL('http://localhost/admin/components/notes') },
		to: { url: new URL(`http://localhost${path}`) },
		willUnload: false,
		cancel
	} as unknown as Parameters<typeof callback>[0]);
	return cancel;
}

/**
 * The page of Notes with its erase chosen and not saved: Notes removed (data
 * kept) and saved, then "Erase the data" confirmed. The apply waits at a gate
 * the test opens. `elsewhere` is what another administrator did meanwhile.
 */
async function erasePending(elsewhere: 'added again' | 'erased') {
	mock = createMockApi({ latencyMs: 0, preset: 'ready', storage: memoryStorage() });
	let gate!: () => void;
	const opened = new Promise<void>((resolve) => (gate = resolve));
	open = gate;
	let held = false;
	vi.spyOn(api, 'adminAddons').mockImplementation(() => mock.adminAddons());
	vi.spyOn(api, 'addonImpact').mockImplementation((id) => mock.addonImpact(id));
	vi.spyOn(api, 'me').mockImplementation(() => mock.me());
	vi.spyOn(api, 'applyAddons').mockImplementation(async (request: ApplyAddonsRequest) => {
		if (held) await opened;
		return mock.applyAddons(request);
	});
	instance = mount(Host, { target: document.body, props: { id: 'notes' } });
	await settle();
	await click(cardButton('notes'));
	await click(submit());
	await click(buttonOf(saveBar()!, m.action_save()));
	expect(card('notes')!.dataset.status).toBe('removed');
	const eraser = card('notes')!.querySelector<HTMLButtonElement>('button[data-action="erase"]')!;
	await click(eraser);
	typeInto(document.querySelector<HTMLInputElement>('#addon-confirm')!, 'notes');
	await click(submit());
	expect(pending.count).toBe(1);
	// Another administrator, before this one saves.
	const notes = (await mock.adminAddons()).addons.find((a) => a.id === 'notes')!;
	if (elsewhere === 'added again') {
		await mock.applyAddons({ changes: [{ id: 'notes', action: 'add' }] });
	} else {
		await mock.applyAddons({
			changes: [
				{
					id: 'notes',
					action: 'remove',
					data: 'erase',
					confirmName: 'notes',
					from: 'removed',
					...(notes.addedAt === null ? {} : { addedAt: notes.addedAt })
				}
			]
		});
	}
	held = true;
}

beforeAll(async () => {
	await import('#lib/forms/LeaveDialog.svelte');
});

beforeEach(() => {
	session.addons = [];
	session.user = { id: 1, username: 'sam', isAdmin: true } as unknown as User;
	vi.mocked(goto).mockClear();
	vi.mocked(beforeNavigate).mockClear();
});

afterEach(() => {
	open();
	if (instance) void unmount(instance);
	instance = null;
	pending.settleWaiting(false);
	document.body.innerHTML = '';
	session.user = null;
	vi.restoreAllMocks();
});

describe.each([
	['changed', 'added again' as const],
	['no_data', 'erased' as const]
])('a 409 %s that empties the list', (kind, elsewhere) => {
	it('R1 leaving while the save runs: the person stays, the message is shown and has the focus', async () => {
		await erasePending(elsewhere);
		await click(buttonOf(saveBar()!, m.action_save()));
		expect(pending.saving).toBe(true);
		navigate('/files');
		await settle();
		expect(dialog()!.textContent).toContain(m.leave_saving_title());
		open();
		await settle();
		expect(pending.count).toBe(0);
		expect(goto).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
		expect(refusal()!.dataset.failure).toBe(kind);
		expect(document.activeElement).toBe(refusal());
	});

	it('R1 "Save and leave": the person stays, the message is shown and has the focus', async () => {
		await erasePending(elsewhere);
		navigate('/files');
		await settle();
		expect(dialog()!.textContent).toContain(m.leave_title());
		await click(buttonOf(dialog()!, m.leave_save()));
		open();
		await settle();
		expect(pending.count).toBe(0);
		expect(goto).not.toHaveBeenCalled();
		expect(refusal()!.dataset.failure).toBe(kind);
	});
});
