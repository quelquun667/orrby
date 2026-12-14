import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import * as m from '#lib/paraglide/messages.js';
import MoveProgress from './MoveProgress.svelte';
import { button, click, move, settle } from './move-fixtures.ts';
import type { StorageMove } from '#lib/api/types.ts';

/*
 * The copy in progress: the bar and the figures, the buttons of each state,
 * and the question before a cancel (the copies already made are erased).
 */
let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

function show(over: Partial<StorageMove> = {}) {
	const actions = { onpause: vi.fn(), onresume: vi.fn(), oncancel: vi.fn() };
	mounted.push(
		mount(MoveProgress, { target: document.body, props: { move: move(over), ...actions } })
	);
	flushSync();
	return actions;
}

describe('the figures', () => {
	it('shows the state, the share copied, the files and the time left', () => {
		show();
		expect(document.querySelector('[data-testid="move-state"]')?.textContent).toBe(
			m.move_state_copying()
		);
		const text =
			document.querySelector('[data-testid="move-progress-text"]')?.textContent ?? '';
		expect(text).toMatch(/27 % · 12,400 \/ 48,213 files/);
		expect(text).toMatch(/about 18/);
		expect(document.querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe(
			'27'
		);
	});

	it('says why a copy is paused', () => {
		show({ state: 'paused', reason: 'outage' });
		expect(document.body.textContent).toContain(m.move_reason_outage());
	});
});

describe('buttons', () => {
	it('says a pause the administrator asked for plainly, and a pause Orrby made as an alert', () => {
		show({ state: 'paused', reason: 'admin' });
		expect(document.body.textContent).toContain(m.move_reason_admin());
		expect(document.querySelector('[role="alert"]')).toBeNull();
		expect(document.querySelector('[data-testid="move-paused-by-admin"]')?.textContent).toBe(
			m.move_reason_admin()
		);
		for (const component of mounted) void unmount(component);
		mounted = [];
		document.body.innerHTML = '';
		show({ state: 'paused', reason: 'outage' });
		expect(document.querySelector('[role="alert"]')?.textContent).toContain(
			m.move_reason_outage()
		);
		expect(document.querySelector('[data-testid="move-paused-by-admin"]')).toBeNull();
	});

	it('pauses a running copy, and only then', () => {
		const actions = show();
		expect(button(m.move_resume())).toBeUndefined();
		click(button(m.move_pause()));
		expect(actions.onpause).toHaveBeenCalledOnce();
	});

	it('resumes a paused copy, and only then', () => {
		const actions = show({ state: 'paused', reason: 'admin' });
		expect(button(m.move_pause())).toBeUndefined();
		click(button(m.move_resume()));
		expect(actions.onresume).toHaveBeenCalledOnce();
	});

	it('has no button while it switches', () => {
		show({ state: 'freezing' });
		expect(button(m.move_pause())).toBeUndefined();
		expect(button(m.move_cancel())).toBeUndefined();
	});
});

describe('cancel asks', () => {
	it('asks first, says what happens, and cancels only on the second answer', async () => {
		const actions = show();
		click(button(m.move_cancel()));
		await settle();
		expect(actions.oncancel).not.toHaveBeenCalled();
		const text = document.querySelector('[data-slot="dialog-content"]')?.textContent ?? '';
		expect(text).toContain(m.move_cancel_title());
		expect(text).toContain(m.move_cancel_text());
		click(button(m.move_cancel_confirm()));
		await settle();
		expect(actions.oncancel).toHaveBeenCalledOnce();
	});

	it('keeps the copy when the person answers "Keep copying"', async () => {
		const actions = show();
		click(button(m.move_cancel()));
		await settle();
		click(button(m.move_cancel_keep()));
		await settle();
		expect(actions.oncancel).not.toHaveBeenCalled();
	});
});
