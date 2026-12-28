import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Space } from '#lib/api/types.ts';
import { clipboard } from '#lib/files/clipboard.svelte.ts';
import { handlePaste } from '#lib/files/copy.ts';
import { explorer } from '#lib/files/explorer.svelte.ts';
import { spaces } from '#lib/files/spaces.svelte.ts';
import { clipboardEventApplies } from './keys.ts';

const sendFiles = vi.hoisted(() => vi.fn(() => Promise.resolve()));
vi.mock('#lib/files/actions-gate.ts', async (original) => ({
	...(await original<typeof import('#lib/files/actions-gate.ts')>()),
	sendFiles
}));

/*
 * Ctrl+V after a click on the empty space of the list: the browser gives the
 * focus to the list region itself (`section[data-file-list]`, tabindex -1) and
 * fires the paste event on it. The same chain as the app's layout runs here,
 * on a real focused element and a real ClipboardEvent carrying a PNG.
 */

let section: HTMLElement;
let button: HTMLElement;

function listen(): () => void {
	const onpaste = (event: ClipboardEvent) => {
		if (
			clipboardEventApplies({
				onExplorer: true,
				modalOpen: false,
				target: event.target as HTMLElement | null
			})
		)
			handlePaste(event);
	};
	window.addEventListener('paste', onpaste);
	return () => window.removeEventListener('paste', onpaste);
}

function paste(on: Element): ClipboardEvent {
	// jsdom has no DataTransfer: the paste carries what the app reads of it.
	const file = new File([new Uint8Array([137, 80, 78, 71])], 'image.png', { type: 'image/png' });
	const event = new Event('paste', { bubbles: true, cancelable: true }) as ClipboardEvent;
	Object.defineProperty(event, 'clipboardData', {
		value: { items: [{ kind: 'file', getAsFile: () => file }], files: [file] }
	});
	on.dispatchEvent(event);
	return event;
}

beforeEach(() => {
	sendFiles.mockClear();
	clipboard.clear();
	vi.spyOn(spaces, 'changed').mockImplementation(() => {});
	explorer.status = 'ready';
	explorer.space = { id: 1, kind: 'personal', name: 'Mes fichiers' } as Space;
	explorer.folder = null;
	explorer.collection = null;
	document.body.innerHTML =
		'<aside><button id="nav">Mes fichiers</button></aside>' +
		'<section data-file-list tabindex="-1"><button id="tool">Trier</button>' +
		'<div data-file-row tabindex="0" id="row">a.txt</div></section>';
	section = document.querySelector('section') as HTMLElement;
	button = document.getElementById('tool') as HTMLElement;
});

afterEach(() => {
	document.body.innerHTML = '';
	explorer.status = 'loading';
	explorer.space = null;
	vi.restoreAllMocks();
});

describe('Ctrl+V with the focus on the list region', () => {
	it('sends a pasted screenshot when the list itself has the focus', () => {
		const stop = listen();
		section.focus();
		expect(document.activeElement).toBe(section);
		const event = paste(document.activeElement as Element);
		stop();
		expect(event.defaultPrevented).toBe(true);
		expect(sendFiles).toHaveBeenCalledTimes(1);
		const [items] = sendFiles.mock.calls[0] as unknown as [{ relativePath: string }[]];
		expect(items[0]?.relativePath).toMatch(
			/^(Capture|Screenshot) \d{4}-\d{2}-\d{2} \d{2}-\d{2}-\d{2}\.png$/
		);
	});

	it('still sends it from a row and from the page body', () => {
		const stop = listen();
		paste(document.getElementById('row') as Element);
		paste(document.body);
		stop();
		expect(sendFiles).toHaveBeenCalledTimes(2);
	});

	it('leaves the paste alone on a control inside the list and on the sidebar', () => {
		const stop = listen();
		paste(button);
		paste(document.getElementById('nav') as Element);
		stop();
		expect(sendFiles).not.toHaveBeenCalled();
	});
});
