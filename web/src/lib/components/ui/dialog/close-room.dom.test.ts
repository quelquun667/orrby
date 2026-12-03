import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import CloseRoomHost from './CloseRoomHost.test-host.svelte';

/*
 * A long title must not run under the close button (owner's decision,
 * 2026-12-03). The header keeps the room once, for every dialog: the content
 * says whether it shows the button, and the header reads that from its
 * ancestor. jsdom does not compute Tailwind, so the test checks the contract
 * between the two: the mark on the content and the classes of the header.
 */
let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

function open(showCloseButton: boolean) {
	mounted.push(mount(CloseRoomHost, { target: document.body, props: { showCloseButton } }));
	flushSync();
	return {
		content: document.querySelector<HTMLElement>('[data-slot="dialog-content"]')!,
		header: document.querySelector<HTMLElement>('[data-slot="dialog-header"]')!,
		close: document.querySelector('button[type="button"]')
	};
}

describe('the room kept for the close button', () => {
	it('is given to the header when the dialog has a close button', () => {
		const { content, header, close } = open(true);
		expect(close).not.toBeNull();
		expect(content.hasAttribute('data-close-button')).toBe(true);
		expect(content.classList.contains('group/dialog')).toBe(true);
		expect(header.className).toContain('group-data-[close-button]/dialog:pe-8');
		expect(header.className).toContain('group-data-[close-button]/dialog:pointer-coarse:pe-11');
	});

	it('is not given when the dialog has no close button', () => {
		const { content, close } = open(false);
		expect(close).toBeNull();
		expect(content.hasAttribute('data-close-button')).toBe(false);
	});
});
