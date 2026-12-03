import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { shell } from '#lib/shell/shell.svelte.ts';
import LayoutHost from './LayoutHost.test-host.svelte';

/*
 * Ctrl+K (Cmd+K on a Mac) opens the palette from any page, even from inside a
 * text field; the explorer's folder filter has its own key ("/"). The layout
 * is where the keys are heard, so it is mounted for real.
 */
let instance: object | null = null;

beforeEach(() => {
	vi.spyOn(api, 'listSpaces').mockResolvedValue({ spaces: [] } as never);
	instance = mount(LayoutHost, { target: document.body });
	flushSync();
});

afterEach(() => {
	shell.paletteOpen = false;
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const press = (init: KeyboardEventInit, target: EventTarget = window) =>
	target.dispatchEvent(
		new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })
	);

describe('the palette shortcut', () => {
	it('Ctrl+K opens the palette, and stops the browser from using the key', () => {
		const allowed = press({ key: 'k', ctrlKey: true });
		expect(shell.paletteOpen).toBe(true);
		expect(allowed).toBe(false);
	});

	it('Cmd+K opens it too', () => {
		press({ key: 'k', metaKey: true });
		expect(shell.paletteOpen).toBe(true);
	});

	it('opens from inside a text field', () => {
		const field = document.createElement('input');
		document.body.append(field);
		field.focus();
		press({ key: 'k', ctrlKey: true }, field);
		expect(shell.paletteOpen).toBe(true);
	});

	it('"/" does not open it, and does not touch the folder filter off the explorer', () => {
		const focus = vi.spyOn(shell, 'focusSearch');
		press({ key: '/' });
		expect(shell.paletteOpen).toBe(false);
		expect(focus).not.toHaveBeenCalled();
	});
});
