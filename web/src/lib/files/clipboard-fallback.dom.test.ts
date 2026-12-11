import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { clipboard } from './clipboard.svelte.ts';

/*
 * Copy and Cut on a page without the asynchronous clipboard API (an `http`
 * address on the local network, #98): the names still reach the computer's
 * clipboard, through a hidden text area and `execCommand('copy')`, and the
 * focus goes back where it was, so the next Ctrl+V pastes what Orrby holds
 * and not an older capture.
 */
const entries = [
	{ id: 'a', name: 'rapport.pdf', kind: 'pdf' as const, spaceId: 1, parentId: null, bytes: 5 },
	{ id: 'b', name: 'notes.md', kind: 'doc' as const, spaceId: 1, parentId: null, bytes: 7 }
];

let written: { text: string; focus: Element | null }[];
let button: HTMLButtonElement;

beforeEach(() => {
	written = [];
	button = document.createElement('button');
	document.body.append(button);
	button.focus();
	vi.stubGlobal('navigator', { ...navigator, clipboard: undefined });
	Object.defineProperty(document, 'execCommand', {
		configurable: true,
		value: vi.fn((command: string) => {
			const area = document.activeElement as HTMLTextAreaElement | null;
			if (command === 'copy' && area instanceof HTMLTextAreaElement) {
				written.push({ text: area.value, focus: area });
			}
			return true;
		})
	});
});

afterEach(() => {
	clipboard.clear();
	document.body.innerHTML = '';
	vi.unstubAllGlobals();
	Reflect.deleteProperty(document, 'execCommand');
});

describe('Copy and Cut without navigator.clipboard', () => {
	it('writes the names, one per line, with execCommand("copy") on a hidden text area', () => {
		clipboard.copy(entries);
		expect(document.execCommand).toHaveBeenCalledWith('copy');
		expect(written.map((w) => w.text)).toEqual(['rapport.pdf\nnotes.md']);
	});

	it('does the same for Cut', () => {
		clipboard.cut(entries);
		expect(written.map((w) => w.text)).toEqual(['rapport.pdf\nnotes.md']);
		expect(clipboard.mode).toBe('cut');
	});

	it('gives the focus back and leaves no text area behind', () => {
		clipboard.copy(entries);
		expect(document.activeElement).toBe(button);
		expect(document.querySelector('textarea')).toBeNull();
		expect(clipboard.items.map((item) => item.id)).toEqual(['a', 'b']);
	});

	it('keeps what it holds when execCommand is missing or throws', () => {
		(document.execCommand as unknown as ReturnType<typeof vi.fn>).mockImplementation(() => {
			throw new Error('blocked');
		});
		expect(() => clipboard.copy(entries)).not.toThrow();
		expect(clipboard.count).toBe(2);
		expect(document.activeElement).toBe(button);
		expect(document.querySelector('textarea')).toBeNull();
	});

	it('uses the asynchronous API when the page has it, and not the text area', () => {
		const writeText = vi.fn(async () => {});
		vi.stubGlobal('navigator', { clipboard: { writeText } });
		clipboard.copy(entries);
		expect(writeText).toHaveBeenCalledWith('rapport.pdf\nnotes.md');
		expect(document.execCommand).not.toHaveBeenCalled();
	});
});
