import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError, onConfirmRequired } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import { withConfirmDemo } from '#lib/api/mock-confirm.ts';
import type { Api, ApplyAddonsRequest, ConfirmHow } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { TOOLS_COMMAND } from './model.ts';
import Host from './ComponentsHost.test-host.svelte';

/*
 * Administration > Components, mounted for real over the in-memory API: what
 * it shows from an empty state, that nothing is sent before "Save", and what
 * each outcome (state, 409, 500) looks like. The removal dialog's keyboard
 * and focus have their own describe block at the end.
 */
let instance: object | null = null;
let mock: Api;
let apply: ReturnType<typeof vi.fn>;

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

/**
 * The page's erase of Notes chosen now on its card in state `from` (`removed`:
 * its data kept, #173), with the addedAt the list shows now.
 */
async function eraseNotes(
	from: 'added' | 'removed',
	id: 'notes' | 'history' = 'notes'
): Promise<ApplyAddonsRequest> {
	const notes = (await mock.adminAddons()).addons.find((a) => a.id === id)!;
	return {
		changes: [
			{
				id,
				action: 'remove',
				data: 'erase',
				confirmName: id,
				from,
				...(notes.addedAt === null ? {} : { addedAt: notes.addedAt })
			}
		]
	};
}

/** The mock behind the page; with `empty`, nothing is added (Notes and History are erased first). */
async function setup(options: { demo?: 'error' | 'busy' | 'fail'; empty?: boolean } = {}) {
	mock = createMockApi({
		latencyMs: 0,
		preset: 'ready',
		demoAddons: options.demo,
		storage: memoryStorage()
	});
	if (options.empty) {
		// The demo state has Notes and History added: both are erased.
		const erase = async () => {
			const request = await eraseNotes('added');
			request.changes.push(...(await eraseNotes('added', 'history')).changes);
			return request;
		};
		// A `busy` demo refuses the first apply it sees: the second one goes through.
		try {
			await mock.applyAddons(await erase());
		} catch {
			await mock.applyAddons(await erase());
		}
	}
	apply = vi.fn((request: ApplyAddonsRequest) => mock.applyAddons(request));
	vi.spyOn(api, 'adminAddons').mockImplementation(() => mock.adminAddons());
	vi.spyOn(api, 'addonImpact').mockImplementation((id) => mock.addonImpact(id));
	vi.spyOn(api, 'applyAddons').mockImplementation(apply as never);
	vi.spyOn(api, 'me').mockImplementation(() => mock.me());
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function open() {
	instance = mount(Host, { target: document.body });
	await settle();
}

const card = (id: string) => document.querySelector<HTMLElement>(`[data-addon="${id}"]`);
const cardButton = (id: string) => card(id)!.querySelector<HTMLButtonElement>('button')!;
const saveBar = () => document.querySelector<HTMLElement>('[data-slot="save-bar"]');
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const alert = () => document.querySelector<HTMLElement>('[data-failure]');

async function click(button: HTMLElement | null | undefined) {
	expect(button).toBeTruthy();
	button!.click();
	await settle();
}

async function save() {
	const button = [...saveBar()!.querySelectorAll('button')].find(
		(b) => b.textContent?.trim() === m.action_save()
	);
	await click(button);
}

function typeInto(input: HTMLInputElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

const names = {
	notes: () => m.addon_notes_name(),
	video: () => m.addon_videopreviews_name()
};

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.settleWaiting(false);
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

beforeEach(() => {
	session.addons = [];
});

describe('from an empty state (nothing added)', () => {
	it('lists every component under Available, none under Added, and no save bar', async () => {
		await setup({ empty: true });
		await open();
		expect(document.body.textContent).toContain(m.addons_added_empty());
		expect(card('notes')!.dataset.status).toBe('available');
		expect(card('videopreviews')!.dataset.status).toBe('available');
		expect(saveBar()).toBeNull();
		expect(apply).not.toHaveBeenCalled();
	});

	it('adds only on Save: the click marks it, the bar counts it, nothing is sent', async () => {
		await setup({ empty: true });
		await open();
		await click(cardButton('notes'));
		expect(card('notes')!.dataset.status).toBe('will_add');
		expect(saveBar()!.textContent).toContain(m.pending_count({ count: 1 }));
		expect(apply).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);

		await save();
		expect(apply).toHaveBeenCalledTimes(1);
		expect(apply).toHaveBeenCalledWith({ changes: [{ id: 'notes', action: 'add' }] });
		expect(card('notes')!.dataset.status).toBe('running');
		expect(saveBar()).toBeNull();
	});

	it('undoes a pending add: the bar goes away and nothing was sent', async () => {
		await setup({ empty: true });
		await open();
		await click(cardButton('notes'));
		expect(saveBar()).not.toBeNull();
		await click(cardButton('notes'));
		expect(card('notes')!.dataset.status).toBe('available');
		expect(saveBar()).toBeNull();
		expect(apply).not.toHaveBeenCalled();
	});

	it('Cancel in the bar drops every pending choice', async () => {
		await setup({ empty: true });
		await open();
		await click(cardButton('notes'));
		await click(cardButton('videopreviews'));
		expect(pending.count).toBe(2);
		const cancel = [...saveBar()!.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.action_cancel()
		);
		await click(cancel);
		expect(pending.count).toBe(0);
		expect(apply).not.toHaveBeenCalled();
	});

	it('sends several changes in a single call', async () => {
		await setup({ empty: true });
		await open();
		await click(cardButton('videopreviews'));
		await click(cardButton('notes'));
		await save();
		expect(apply).toHaveBeenCalledTimes(1);
		expect(apply.mock.calls[0][0]).toEqual({
			changes: [
				{ id: 'notes', action: 'add' },
				{ id: 'videopreviews', action: 'add' }
			]
		});
	});
});

describe('the states of a component', () => {
	it('waiting for Tools: shows the command with a copy button that copies it', async () => {
		await setup({ empty: true });
		const writeText = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		await open();
		await click(cardButton('videopreviews'));
		await save();
		const waiting = card('videopreviews')!;
		expect(waiting.dataset.status).toBe('waiting_tools');
		expect(waiting.textContent).toContain(TOOLS_COMMAND);
		const copy = [...waiting.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.addons_tools_copy()
		);
		await click(copy);
		expect(writeText).toHaveBeenCalledWith('docker compose --profile outils up -d');
	});

	it('in error: shows the reason the server gave', async () => {
		await setup({ demo: 'error', empty: true });
		await open();
		await click(cardButton('videopreviews'));
		await save();
		const failing = card('videopreviews')!;
		expect(failing.dataset.status).toBe('error');
		expect(failing.querySelector('[role="alert"]')!.textContent).toContain(
			'The worker stopped after 3 failures'
		);
	});

	it('a removed component says its data is kept, and Add brings it back', async () => {
		await setup();
		await open();
		await click(cardButton('notes'));
		await click(document.querySelector<HTMLButtonElement>('button[type="submit"]'));
		await save();
		const removed = card('notes')!;
		expect(removed.dataset.status).toBe('removed');
		expect(removed.textContent).toContain(m.addons_removed_note());
		await click(cardButton('notes'));
		await save();
		expect(apply).toHaveBeenLastCalledWith({ changes: [{ id: 'notes', action: 'add' }] });
		expect(card('notes')!.dataset.status).toBe('running');
	});
});

describe('removing', () => {
	it('keeps the data by default: Remove only marks it, Save sends it', async () => {
		await setup();
		await open();
		await click(cardButton('notes'));
		expect(dialog()).not.toBeNull();
		expect(document.querySelector<HTMLInputElement>('input[value="keep"]')!.checked).toBe(true);
		expect(apply).not.toHaveBeenCalled();
		await click(document.querySelector<HTMLButtonElement>('button[type="submit"]'));
		expect(dialog()).toBeNull();
		expect(card('notes')!.dataset.status).toBe('will_remove');
		expect(apply).not.toHaveBeenCalled();
		await save();
		expect(apply).toHaveBeenCalledWith({
			changes: [{ id: 'notes', action: 'remove', data: 'keep' }]
		});
	});

	it('shows the counts and the warnings the server sends, with the core keys', async () => {
		await setup();
		await open();
		await click(cardButton('notes'));
		const text = dialog()!.textContent!;
		expect(text).toContain(m.addon_notes_impact_notes({ count: 6 }));
		expect(text).toContain(m.addons_impact_links({ count: 4 }));
	});

	it('erases only once the identifier is typed exactly, and says it is not the name', async () => {
		await setup();
		await open();
		await click(cardButton('notes'));
		await click(document.querySelector('input[value="erase"]'));
		const submit = document.querySelector<HTMLButtonElement>('button[type="submit"]')!;
		const field = document.querySelector<HTMLInputElement>('#addon-confirm')!;
		expect(submit.disabled).toBe(true);
		expect(dialog()!.textContent).toContain(m.addons_confirm_hint({ id: 'notes' }));
		// The translated name, a capital, a trailing space: none of them is the identifier.
		for (const wrong of [names.notes(), 'Notes', 'notes ', 'note']) {
			typeInto(field, wrong);
			expect(submit.disabled, JSON.stringify(wrong)).toBe(true);
		}
		expect(apply).not.toHaveBeenCalled();
		typeInto(field, 'notes');
		expect(submit.disabled).toBe(false);
		await click(submit);
		expect(card('notes')!.dataset.status).toBe('will_erase');
		expect(apply).not.toHaveBeenCalled();
		const sent = await eraseNotes('added');
		await save();
		expect(apply).toHaveBeenCalledWith(sent);
		expect(card('notes')!.dataset.status).toBe('available');
		expect(card('notes')!.textContent).not.toContain(m.addons_removed_note());
	});

	it('a dialog closed without confirming changes nothing', async () => {
		await setup();
		await open();
		await click(cardButton('notes'));
		const cancel = [...dialog()!.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.action_cancel()
		);
		await click(cancel);
		expect(dialog()).toBeNull();
		expect(pending.count).toBe(0);
		expect(card('notes')!.dataset.status).toBe('running');
	});
});

describe('when the save does not go through', () => {
	it('409 addon_busy: says so clearly, loses nothing, and the next save goes through', async () => {
		await setup({ demo: 'busy' });
		await open();
		await click(cardButton('videopreviews'));
		await save();
		expect(alert()!.dataset.failure).toBe('busy');
		expect(alert()!.textContent).toContain(m.addons_save_busy());
		expect(pending.count).toBe(1);
		expect(card('videopreviews')!.dataset.status).toBe('will_add');
		await save();
		expect(alert()).toBeNull();
		expect(card('videopreviews')!.dataset.status).toBe('waiting_tools');
	});

	it('500: shows the server message as it is, keeps what is still to do, shows what was done', async () => {
		await setup({ demo: 'fail', empty: true });
		await open();
		await click(cardButton('notes'));
		await click(cardButton('videopreviews'));
		await save();
		const failure = alert()!;
		expect(failure.dataset.failure).toBe('server');
		expect(failure.textContent).toContain('The change stopped at "add videopreviews"');
		expect(failure.textContent).toContain('Done before it: added notes.');
		// Notes was added before the failure; the add of videopreviews is still pending.
		expect(card('notes')!.dataset.status).toBe('running');
		expect(card('videopreviews')!.dataset.status).toBe('will_add');
		expect(pending.count).toBe(1);
	});

	it('shows a state in error from the answer without hiding the other cards', async () => {
		await setup({ demo: 'error', empty: true });
		await open();
		await click(cardButton('notes'));
		await click(cardButton('videopreviews'));
		await save();
		expect(card('notes')!.dataset.status).toBe('running');
		expect(card('videopreviews')!.dataset.status).toBe('error');
	});
});

describe('leaving with changes', () => {
	it('opens the dialog with three buttons, and Stay keeps them', async () => {
		await setup({ empty: true });
		await open();
		await click(cardButton('notes'));
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		await settle();
		const labels = [...dialog()!.querySelectorAll('button')].map((b) => b.textContent?.trim());
		expect(labels).toEqual([m.leave_stay(), m.leave_discard(), m.leave_save()]);
		await click(dialog()!.querySelector('button'));
		expect(leave).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
	});

	it('does not ask when nothing is pending', async () => {
		await setup({ empty: true });
		await open();
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		await settle();
		expect(dialog()).toBeNull();
		expect(leave).toHaveBeenCalled();
	});
});

describe('the removal dialog: keyboard and focus', () => {
	const key = (target: EventTarget, name: string) =>
		target.dispatchEvent(
			new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
		);
	const controls = (root: HTMLElement) =>
		[...root.querySelectorAll<HTMLElement>('button, input, a[href]')].filter(
			(node) => !node.hasAttribute('disabled')
		);

	async function openRemove() {
		await setup();
		await open();
		const opener = cardButton('notes');
		opener.focus();
		await click(opener);
		return opener;
	}

	it('puts the focus on its first control when it opens', async () => {
		await openRemove();
		const first = dialog()!.querySelector('input[value="keep"]');
		expect(document.activeElement).toBe(first);
	});

	it('keeps Tab inside: from the last control it wraps, and focus cannot leave', async () => {
		const opener = await openRemove();
		const all = controls(dialog()!);
		all.at(-1)!.focus();
		key(all.at(-1)!, 'Tab');
		await settle();
		expect(dialog()!.contains(document.activeElement)).toBe(true);
		opener.focus();
		await settle();
		expect(dialog()!.contains(document.activeElement)).toBe(true);
	});

	it('closes on Escape without changing anything', async () => {
		await openRemove();
		key(document.activeElement!, 'Escape');
		await settle();
		expect(dialog()).toBeNull();
		expect(pending.count).toBe(0);
	});

	it('gives the focus back to the button that opened it', async () => {
		const opener = await openRemove();
		key(document.activeElement!, 'Escape');
		await settle();
		expect(document.activeElement).toBe(opener);
	});

	it('gives it back to the same button after a choice, which then reads Undo', async () => {
		const opener = await openRemove();
		await click(document.querySelector<HTMLButtonElement>('button[type="submit"]'));
		expect(document.activeElement).toBe(opener);
		expect(opener.textContent?.trim()).toBe(m.addons_action_undo());
	});
});

describe('review of #120: what is sent is what the page shows', () => {
	it('a save running locks the cards: an Undo cannot hide an erase already sent', async () => {
		await setup();
		await open();
		await click(cardButton('notes'));
		await click(document.querySelector('input[value="erase"]'));
		typeInto(document.querySelector<HTMLInputElement>('#addon-confirm')!, 'notes');
		await click(document.querySelector<HTMLButtonElement>('button[type="submit"]'));
		await click(cardButton('videopreviews'));
		let release: () => void = () => {};
		apply.mockImplementationOnce(
			(request: ApplyAddonsRequest) =>
				new Promise((resolve) => {
					release = () => resolve(mock.applyAddons(request));
				})
		);
		const sent = await eraseNotes('added');
		await save();
		expect(apply).toHaveBeenCalledTimes(1);
		expect(apply.mock.calls[0][0].changes).toContainEqual(sent.changes[0]);
		expect(cardButton('notes').disabled).toBe(true);
		expect(cardButton('videopreviews').disabled).toBe(true);
		// A click anyway (an old focus, a script): the erase stays shown as sent.
		await click(cardButton('notes'));
		expect(card('notes')!.dataset.status).toBe('will_erase');
		release();
		await settle();
		expect(card('notes')!.dataset.status).toBe('available');
		expect(cardButton('notes').disabled).toBe(false);
		expect(pending.count).toBe(0);
	});

	it('Erase then Cancel, then the dialog again: Keep is chosen and no field asks for the id', async () => {
		await setup();
		await open();
		await click(cardButton('notes'));
		await click(document.querySelector('input[value="erase"]'));
		typeInto(document.querySelector<HTMLInputElement>('#addon-confirm')!, 'notes');
		const cancel = [...dialog()!.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.action_cancel()
		);
		await click(cancel);
		expect(pending.count).toBe(0);
		await click(cardButton('notes'));
		expect(document.querySelector<HTMLInputElement>('input[value="keep"]')!.checked).toBe(true);
		expect(document.querySelector('#addon-confirm')).toBeNull();
		await click(document.querySelector<HTMLButtonElement>('button[type="submit"]'));
		expect(card('notes')!.dataset.status).toBe('will_remove');
		await save();
		expect(apply).toHaveBeenCalledWith({
			changes: [{ id: 'notes', action: 'remove', data: 'keep' }]
		});
	});

	it('Erase, the id typed, then Keep: the data is kept', async () => {
		await setup();
		await open();
		await click(cardButton('notes'));
		await click(document.querySelector('input[value="erase"]'));
		typeInto(document.querySelector<HTMLInputElement>('#addon-confirm')!, 'notes');
		await click(document.querySelector('input[value="keep"]'));
		await click(document.querySelector<HTMLButtonElement>('button[type="submit"]'));
		await save();
		expect(apply).toHaveBeenCalledWith({
			changes: [{ id: 'notes', action: 'remove', data: 'keep' }]
		});
	});

	it('the server message of a 500 is text: its markup is shown, never run', async () => {
		await setup();
		await open();
		await click(cardButton('videopreviews'));
		const message = '<img src=x onerror="globalThis.hacked=1">‮exe.txt ' + 'x'.repeat(5000);
		apply.mockRejectedValueOnce(new ApiError(500, 'internal', message));
		await save();
		const failure = alert()!;
		expect(failure.dataset.failure).toBe('server');
		expect(failure.querySelector('img')).toBeNull();
		expect(failure.textContent).toContain('<img src=x');
		expect((globalThis as { hacked?: number }).hacked).toBeUndefined();
	});
});

describe('review of #120: the removal dialog form', () => {
	it('a submit with the id not typed (Enter, a script) keeps the dialog open and marks nothing', async () => {
		await setup();
		await open();
		await click(cardButton('notes'));
		await click(document.querySelector('input[value="erase"]'));
		const field = document.querySelector<HTMLInputElement>('#addon-confirm')!;
		for (const typed of ['', 'Notes', 'notes ']) {
			typeInto(field, typed);
			field.form!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
			await settle();
			expect(dialog(), JSON.stringify(typed)).not.toBeNull();
			expect(pending.count).toBe(0);
		}
		expect(card('notes')!.dataset.status).toBe('running');
	});
});

describe('the removal dialog waits for the counts before erasing', () => {
	const submit = () => document.querySelector<HTMLButtonElement>('button[type="submit"]')!;
	const retry = () =>
		[...dialog()!.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.action_retry()
		);
	const idField = () => document.querySelector<HTMLInputElement>('#addon-confirm')!;
	const submitForm = () =>
		idField().form!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));

	it('while the counts load, erasing cannot be confirmed even with the id typed', async () => {
		await setup();
		let release!: () => void;
		const held = new Promise<void>((resolve) => (release = resolve));
		vi.spyOn(api, 'addonImpact').mockImplementation(async (id) => {
			await held;
			return mock.addonImpact(id);
		});
		await open();
		await click(cardButton('notes'));
		expect(dialog()!.textContent).toContain(m.addons_impact_loading());
		await click(document.querySelector('input[value="erase"]'));
		typeInto(idField(), 'notes');
		expect(submit().disabled).toBe(true);
		submitForm();
		await settle();
		expect(dialog()).not.toBeNull();
		expect(pending.count).toBe(0);
		release();
		await settle();
		expect(submit().disabled).toBe(false);
	});

	it('when the counts fail: an error and Retry, erasing stays blocked, keeping stays possible', async () => {
		await setup();
		const impact = vi
			.spyOn(api, 'addonImpact')
			.mockRejectedValue(new ApiError(500, 'internal', 'boom'));
		await open();
		await click(cardButton('notes'));
		expect(dialog()!.querySelector('[role="alert"]')!.textContent).toContain(
			m.addons_impact_error()
		);
		expect(retry()).toBeTruthy();
		// Keeping the data needs no count.
		expect(submit().disabled).toBe(false);
		await click(document.querySelector('input[value="erase"]'));
		typeInto(idField(), 'notes');
		expect(submit().disabled).toBe(true);
		submitForm();
		await settle();
		expect(dialog()).not.toBeNull();
		expect(pending.count).toBe(0);
		// Retry asks the server again; once the counts show, erasing is possible.
		impact.mockImplementation((id) => mock.addonImpact(id));
		await click(retry());
		expect(dialog()!.textContent).toContain(m.addon_notes_impact_notes({ count: 6 }));
		expect(submit().disabled).toBe(false);
		expect(idField().value).toBe('notes');
	});

	it('an "uncounted" warning in a successful answer is not a failure: erasing stays possible', async () => {
		await setup();
		vi.spyOn(api, 'addonImpact').mockResolvedValue({
			counts: [],
			warnings: ['addons_impact_warning_uncounted']
		} as never);
		await open();
		await click(cardButton('notes'));
		expect(dialog()!.querySelector('[role="alert"]')).toBeNull();
		await click(document.querySelector('input[value="erase"]'));
		typeInto(idField(), 'notes');
		expect(submit().disabled).toBe(false);
	});
});

describe('a 500 of apply: a translated sentence first, then the server message', () => {
	it('shows the sentence of the interface language before the English text of the server', async () => {
		await setup({ demo: 'fail', empty: true });
		await open();
		await click(cardButton('notes'));
		await click(cardButton('videopreviews'));
		await save();
		const text = alert()!.textContent!;
		expect(text).toContain(m.addons_save_server());
		expect(text.indexOf(m.addons_save_server())).toBeLessThan(
			text.indexOf('The change stopped at')
		);
		expect(m.addons_save_server({}, { locale: 'fr' })).toBe(
			'L’enregistrement s’est arrêté en route. Détail du serveur :'
		);
		expect(m.addons_save_server({}, { locale: 'en' })).toBe(
			'The save stopped on the way. Server detail:'
		);
	});
});

describe('erasing the data of a removed component (#173)', () => {
	const eraseButton = (id: string) =>
		card(id)!.querySelector<HTMLButtonElement>('button[data-action="erase"]');
	const submit = () => document.querySelector<HTMLButtonElement>('button[type="submit"]')!;
	const idField = () => document.querySelector<HTMLInputElement>('#addon-confirm');
	const retry = () =>
		[...dialog()!.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.action_retry()
		);
	const key = (target: EventTarget, name: string) =>
		target.dispatchEvent(
			new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
		);

	/** Notes removed with its data kept, saved; nothing sent since. */
	async function removedNotes(options: { impact?: 'fail' } = {}) {
		await setup();
		if (options.impact === 'fail') {
			vi.spyOn(api, 'addonImpact').mockRejectedValue(new ApiError(500, 'internal', 'boom'));
		}
		await open();
		await click(cardButton('notes'));
		await click(submit());
		await save();
		expect(card('notes')!.dataset.status).toBe('removed');
		apply.mockClear();
	}

	async function openErase() {
		const opener = eraseButton('notes')!;
		opener.focus();
		await click(opener);
		return opener;
	}

	it('the removed card offers "Erase the data" after Add; an added or never added card does not', async () => {
		await removedNotes();
		const button = eraseButton('notes');
		expect(button).not.toBeNull();
		expect(button!.getAttribute('aria-label')).toBe(
			m.addons_action_erase_named({ name: names.notes() })
		);
		expect(cardButton('notes').textContent?.trim()).toBe(m.addons_action_add());
		expect(eraseButton('videopreviews')).toBeNull();
	});

	it('the same dialog, erase only: the counts, the id typed, nothing sent before Save', async () => {
		await removedNotes();
		await openErase();
		const box = dialog()!;
		expect(box.textContent).toContain(m.addons_erase_title({ name: names.notes() }));
		expect(box.querySelector('input[type="radio"]')).toBeNull();
		expect(box.textContent).toContain(m.addon_notes_impact_notes({ count: 6 }));
		expect(box.textContent).toContain(m.addons_impact_links({ count: 4 }));
		expect(box.textContent).toContain(m.addons_confirm_hint({ id: 'notes' }));
		expect(submit().disabled).toBe(true);
		for (const wrong of [names.notes(), 'Notes', 'notes ', '']) {
			typeInto(idField()!, wrong);
			expect(submit().disabled, JSON.stringify(wrong)).toBe(true);
		}
		typeInto(idField()!, 'notes');
		expect(submit().disabled).toBe(false);
		await click(submit());
		expect(dialog()).toBeNull();
		expect(card('notes')!.dataset.status).toBe('will_erase');
		expect(card('notes')!.textContent).toContain(m.addons_state_will_erase_data());
		expect(eraseButton('notes')).toBeNull();
		expect(apply).not.toHaveBeenCalled();
		const sent = await eraseNotes('removed');
		await save();
		expect(apply).toHaveBeenCalledWith(sent);
		// As never added: no note about kept data, nothing more to erase.
		expect(card('notes')!.dataset.status).toBe('available');
		expect(card('notes')!.textContent).not.toContain(m.addons_removed_note());
		expect(eraseButton('notes')).toBeNull();
	});

	it('Undo drops the erase: the card is removed again, with its two buttons', async () => {
		await removedNotes();
		await openErase();
		typeInto(idField()!, 'notes');
		await click(submit());
		await click(cardButton('notes'));
		expect(card('notes')!.dataset.status).toBe('removed');
		expect(pending.count).toBe(0);
		expect(eraseButton('notes')).not.toBeNull();
	});

	it('while the counts load, erasing cannot be confirmed even with the id typed', async () => {
		await removedNotes();
		let release!: () => void;
		const held = new Promise<void>((resolve) => (release = resolve));
		vi.spyOn(api, 'addonImpact').mockImplementation(async (id) => {
			await held;
			return mock.addonImpact(id);
		});
		await openErase();
		expect(dialog()!.textContent).toContain(m.addons_impact_loading());
		typeInto(idField()!, 'notes');
		expect(submit().disabled).toBe(true);
		idField()!.form!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
		await settle();
		expect(dialog()).not.toBeNull();
		expect(pending.count).toBe(0);
		release();
		await settle();
		expect(submit().disabled).toBe(false);
	});

	it('when the counts fail: an error and Retry, erasing stays blocked until they show', async () => {
		await removedNotes({ impact: 'fail' });
		await openErase();
		const alertText = dialog()!.querySelector('[role="alert"]')!.textContent!;
		expect(alertText).toContain(m.addons_erase_impact_error());
		// Nothing to keep here: the removal's "keep the data" hint is not shown.
		expect(alertText).not.toContain(m.addons_impact_error());
		typeInto(idField()!, 'notes');
		expect(submit().disabled).toBe(true);
		idField()!.form!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
		await settle();
		expect(pending.count).toBe(0);
		vi.mocked(api.addonImpact).mockImplementation((id) => mock.addonImpact(id));
		await click(retry());
		expect(dialog()!.textContent).toContain(m.addon_notes_impact_notes({ count: 6 }));
		expect(submit().disabled).toBe(false);
	});

	it('409 addon_no_data (erased meanwhile elsewhere): says so, reads the list again, nothing left pending', async () => {
		await removedNotes();
		await openErase();
		typeInto(idField()!, 'notes');
		await click(submit());
		// Another administrator erased it in the meantime.
		const sent = await eraseNotes('removed');
		await mock.applyAddons(sent);
		await save();
		expect(apply).toHaveBeenCalledWith(sent);
		expect(alert()!.dataset.failure).toBe('no_data');
		expect(alert()!.textContent).toContain(m.addons_save_no_data({ names: names.notes() }));
		expect(card('notes')!.dataset.status).toBe('available');
		expect(pending.count).toBe(0);
	});

	it('409 addon_changed (added again meanwhile): nothing erased, the list read again, the erase dropped and named', async () => {
		await removedNotes();
		await openErase();
		typeInto(idField()!, 'notes');
		await click(submit());
		const sent = await eraseNotes('removed');
		// Another administrator adds Notes again before this one saves.
		await mock.applyAddons({ changes: [{ id: 'notes', action: 'add' }] });
		const reads = vi.mocked(api.adminAddons).mock.calls.length;
		await save();
		expect(apply).toHaveBeenCalledWith(sent);
		expect(vi.mocked(api.adminAddons).mock.calls.length).toBe(reads + 1);
		expect(alert()!.dataset.failure).toBe('changed');
		expect(alert()!.textContent).toContain(m.addons_save_changed({ names: names.notes() }));
		// Still added, its data kept, and no erase left to save.
		expect(card('notes')!.dataset.status).toBe('running');
		expect(pending.count).toBe(0);
		expect((await mock.adminAddons()).addons.find((a) => a.id === 'notes')?.state).toBe(
			'added'
		);
	});

	it('409 addon_changed (added, filled and removed again meanwhile): the same state, another addedAt, nothing erased', async () => {
		await removedNotes();
		await openErase();
		typeInto(idField()!, 'notes');
		await click(submit());
		const sent = await eraseNotes('removed');
		// Another administrator adds Notes again, then removes it with its
		// data kept, before this one saves: removed again, added at another date.
		await mock.applyAddons({ changes: [{ id: 'notes', action: 'add' }] });
		await mock.applyAddons({ changes: [{ id: 'notes', action: 'remove', data: 'keep' }] });
		const now = (await mock.adminAddons()).addons.find((a) => a.id === 'notes')!;
		expect(now.state).toBe('removed');
		expect(now.addedAt).not.toBe(sent.changes[0].addedAt);
		await save();
		expect(apply).toHaveBeenCalledWith(sent);
		expect(alert()!.dataset.failure).toBe('changed');
		expect(alert()!.textContent).toContain(m.addons_save_changed({ names: names.notes() }));
		// Still removed with its data, and no erase left to save.
		expect(card('notes')!.dataset.status).toBe('removed');
		expect(pending.count).toBe(0);
		expect((await mock.adminAddons()).addons.find((a) => a.id === 'notes')).toMatchObject({
			state: 'removed',
			addedAt: now.addedAt
		});
	});

	it('409 addon_no_data after a save whose answer was lost: names the component erased already', async () => {
		await removedNotes();
		await openErase();
		typeInto(idField()!, 'notes');
		await click(submit());
		// The erase goes through, but its answer never reaches the page.
		apply.mockImplementationOnce(async (request: ApplyAddonsRequest) => {
			await mock.applyAddons(request);
			throw new ApiError(0, 'network', 'Failed to fetch');
		});
		await save();
		expect(alert()!.dataset.failure).toBe('network');
		expect(pending.count).toBe(1);
		await save();
		expect(apply).toHaveBeenCalledTimes(2);
		expect(alert()!.dataset.failure).toBe('no_data');
		expect(alert()!.textContent).toContain(m.addons_save_no_data({ names: names.notes() }));
		expect(card('notes')!.dataset.status).toBe('available');
		expect(pending.count).toBe(0);
	});

	it('409 addon_unknown_tables: says what to do, nothing changed, the erase still pending', async () => {
		await removedNotes();
		await openErase();
		typeInto(idField()!, 'notes');
		await click(submit());
		apply.mockRejectedValueOnce(new ApiError(409, 'addon_unknown_tables', 'x'));
		await save();
		expect(alert()!.dataset.failure).toBe('unknown_tables');
		expect(alert()!.textContent).toContain(m.addons_save_unknown_tables());
		expect(card('notes')!.dataset.status).toBe('will_erase');
		expect(pending.count).toBe(1);
	});

	describe('keyboard and focus', () => {
		const controls = (root: HTMLElement) =>
			[...root.querySelectorAll<HTMLElement>('button, input, a[href]')].filter(
				(node) => !node.hasAttribute('disabled')
			);

		it('puts the focus on the identifier field, its first control', async () => {
			await removedNotes();
			await openErase();
			expect(document.activeElement).toBe(idField());
		});

		it('keeps Tab inside: from the last control it wraps, and focus cannot leave', async () => {
			await removedNotes();
			const opener = await openErase();
			const all = controls(dialog()!);
			all.at(-1)!.focus();
			key(all.at(-1)!, 'Tab');
			await settle();
			expect(dialog()!.contains(document.activeElement)).toBe(true);
			opener.focus();
			await settle();
			expect(dialog()!.contains(document.activeElement)).toBe(true);
		});

		it('closes on Escape without changing anything, the focus back on "Erase the data"', async () => {
			await removedNotes();
			const opener = await openErase();
			key(document.activeElement!, 'Escape');
			await settle();
			expect(dialog()).toBeNull();
			expect(pending.count).toBe(0);
			expect(document.activeElement).toBe(opener);
		});

		it('after the choice, the focus goes to the card first button, which reads Undo', async () => {
			await removedNotes();
			await openErase();
			typeInto(idField()!, 'notes');
			await click(submit());
			expect(eraseButton('notes')).toBeNull();
			expect(document.activeElement).toBe(cardButton('notes'));
			expect(cardButton('notes').textContent?.trim()).toBe(m.addons_action_undo());
		});
	});
});

describe('an erase asks who you are first (owner decision, 2026-12-03)', () => {
	let asked: ConfirmHow[] = [];
	/** The calls that got past the guard: the "server" behind it. */
	let server: ReturnType<typeof vi.fn>;
	const submit = () => document.querySelector<HTMLButtonElement>('button[type="submit"]')!;
	const idField = () => document.querySelector<HTMLInputElement>('#addon-confirm')!;

	afterEach(() => onConfirmRequired(null));

	/**
	 * The mock in the confirmed mode, its session not confirmed: an erase is
	 * refused with 403 confirm_required until the window confirms. `answer`
	 * is the window's outcome (true: confirmed, false: closed).
	 */
	async function confirmSetup(answer: boolean) {
		await setup();
		server = vi.fn(mock.applyAddons);
		const demo = withConfirmDemo(
			{ ...mock, applyAddons: server as never },
			'password',
			() => Date.now(),
			''
		);
		apply = vi.fn((request: ApplyAddonsRequest) => demo.applyAddons(request));
		vi.spyOn(api, 'applyAddons').mockImplementation(apply as never);
		asked = [];
		onConfirmRequired(async (how) => {
			asked.push(how);
			if (answer) await demo.confirm({ password: 'secret' });
			return answer;
		});
		await open();
	}

	/** Remove Notes with its data erased, the identifier typed: marked, not sent. */
	async function markErase() {
		await click(cardButton('notes'));
		await click(document.querySelector('input[value="erase"]'));
		typeInto(idField(), 'notes');
		await click(submit());
		expect(card('notes')!.dataset.status).toBe('will_erase');
	}

	it('Remove with Erase: the confirmation opens on Save, then the save goes on by itself', async () => {
		await confirmSetup(true);
		await markErase();
		const sent = await eraseNotes('added');
		await save();
		await vi.waitFor(() => expect(server).toHaveBeenCalledTimes(1));
		await settle();
		// One Save: refused once, the window, then the same request again.
		expect(asked).toEqual([{ method: 'password', needsCode: false }]);
		expect(apply).toHaveBeenCalledTimes(1);
		expect(apply).toHaveBeenCalledWith(sent);
		expect(server).toHaveBeenCalledWith(sent);
		expect(alert()).toBeNull();
		expect(card('notes')!.dataset.status).toBe('available');
		expect(pending.count).toBe(0);
	});

	it('Erase the data of a removed component asks it too', async () => {
		await confirmSetup(true);
		// Removed with its data kept: that asks nothing.
		await click(cardButton('notes'));
		await click(submit());
		await save();
		expect(asked).toHaveLength(0);
		expect(card('notes')!.dataset.status).toBe('removed');
		server.mockClear();
		await click(card('notes')!.querySelector<HTMLButtonElement>('button[data-action="erase"]'));
		typeInto(idField(), 'notes');
		await click(submit());
		const sent = await eraseNotes('removed');
		await save();
		await vi.waitFor(() => expect(server).toHaveBeenCalledTimes(1));
		await settle();
		expect(asked).toHaveLength(1);
		expect(server).toHaveBeenCalledWith(sent);
		expect(card('notes')!.dataset.status).toBe('available');
	});

	it('the confirmation closed: nothing changes, and the page says so', async () => {
		await confirmSetup(false);
		await markErase();
		await save();
		expect(asked).toHaveLength(1);
		expect(apply).toHaveBeenCalledTimes(1);
		expect(server).not.toHaveBeenCalled();
		expect(alert()!.dataset.failure).toBe('cancelled');
		expect(alert()!.textContent).toContain(m.confirm_cancelled_note());
		// A choice, not a failure: no red alert, no "did not go through".
		expect(alert()!.getAttribute('role')).toBe('status');
		expect(alert()!.textContent).not.toContain(m.addons_save_failed_title());
		expect(card('notes')!.dataset.status).toBe('will_erase');
		expect(pending.count).toBe(1);
		const notes = (await mock.adminAddons()).addons.find((a) => a.id === 'notes')!;
		expect(notes.state).toBe('added');
	});
});
