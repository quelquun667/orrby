import { afterEach, describe, expect, it, vi } from 'vitest';
import { copyText } from './clipboard.ts';

/*
 * copyText: the clipboard API when the page is secure, a hidden textarea and
 * execCommand('copy') otherwise (plain HTTP has no navigator.clipboard), and
 * `false` only when both fail. jsdom has no execCommand: each test sets one
 * that records what was selected and where the textarea sat.
 */

type Seen = { value: string; inDialog: boolean; focused: boolean };

function noClipboardApi() {
	Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
}

function execCommand(result: boolean | Error) {
	const seen: Seen[] = [];
	const fn = vi.fn((command: string) => {
		const active = document.activeElement;
		if (active instanceof HTMLTextAreaElement) {
			seen.push({
				value: active.value.slice(active.selectionStart, active.selectionEnd),
				inDialog: active.closest('[role="dialog"]') !== null,
				focused: true
			});
		}
		expect(command).toBe('copy');
		if (result instanceof Error) throw result;
		return result;
	});
	Object.defineProperty(document, 'execCommand', { value: fn, configurable: true });
	return { fn, seen };
}

afterEach(() => {
	document.body.innerHTML = '';
	Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
	Reflect.deleteProperty(document, 'execCommand');
	vi.restoreAllMocks();
});

describe('copyText', () => {
	it('uses the clipboard API when it exists', async () => {
		const writeText = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		const exec = execCommand(true);
		expect(await copyText('hello')).toBe(true);
		expect(writeText).toHaveBeenCalledWith('hello');
		expect(exec.fn).not.toHaveBeenCalled();
	});

	it('copies through a hidden textarea when there is no navigator.clipboard (plain HTTP)', async () => {
		noClipboardApi();
		const exec = execCommand(true);
		expect(await copyText('docker compose pull')).toBe(true);
		expect(exec.seen).toEqual([
			{ value: 'docker compose pull', inDialog: false, focused: true }
		]);
		expect(document.querySelector('textarea')).toBeNull();
	});

	it('falls back to the textarea when writeText rejects', async () => {
		const writeText = vi.fn().mockRejectedValue(new DOMException('no', 'NotAllowedError'));
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		const exec = execCommand(true);
		expect(await copyText('x y')).toBe(true);
		expect(writeText).toHaveBeenCalled();
		expect(exec.seen[0]?.value).toBe('x y');
	});

	it('answers false when execCommand refuses, and when it throws', async () => {
		noClipboardApi();
		execCommand(false);
		expect(await copyText('a')).toBe(false);
		execCommand(new Error('boom'));
		expect(await copyText('a')).toBe(false);
		expect(document.querySelector('textarea')).toBeNull();
	});

	it('answers false when writeText rejects and there is no execCommand either', async () => {
		const writeText = vi.fn().mockRejectedValue(new Error('no'));
		Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
		expect(await copyText('a')).toBe(false);
	});

	it('gives the focus and the selection of a field back', async () => {
		noClipboardApi();
		execCommand(true);
		document.body.innerHTML = '<input id="f" value="0123456789"><button id="b">b</button>';
		const field = document.getElementById('f') as HTMLInputElement;
		field.focus();
		field.setSelectionRange(2, 6);
		expect(await copyText('copied')).toBe(true);
		expect(document.activeElement).toBe(field);
		expect([field.selectionStart, field.selectionEnd]).toEqual([2, 6]);
	});

	it('gives the focus of a button back', async () => {
		noClipboardApi();
		execCommand(true);
		document.body.innerHTML = '<button id="b">b</button>';
		const button = document.getElementById('b')!;
		button.focus();
		await copyText('copied');
		expect(document.activeElement).toBe(button);
	});

	it('puts the textarea inside the open dialog, where the focus trap lets it take the focus', async () => {
		noClipboardApi();
		const exec = execCommand(true);
		document.body.innerHTML =
			'<div role="dialog"><button id="b">b</button></div><p id="outside"></p>';
		// A trap like bits-ui's: a field outside the dialog cannot take the focus.
		const dialog = document.querySelector('[role="dialog"]')!;
		const trap = (event: Event) => {
			if (event.target instanceof HTMLElement && !dialog.contains(event.target)) {
				document.getElementById('b')?.focus();
			}
		};
		document.addEventListener('focusin', trap);
		(document.getElementById('b') as HTMLElement).focus();
		const done = await copyText('secret');
		document.removeEventListener('focusin', trap);
		expect(done).toBe(true);
		expect(exec.seen).toEqual([{ value: 'secret', inDialog: true, focused: true }]);
		expect(document.activeElement).toBe(document.getElementById('b'));
	});

	it('finds the dialog even when the focus is on the page behind it', async () => {
		noClipboardApi();
		const exec = execCommand(true);
		document.body.innerHTML =
			'<button id="page">p</button><div role="dialog" aria-modal="true"></div>';
		document.getElementById('page')!.focus();
		await copyText('secret');
		expect(exec.seen[0]?.inDialog).toBe(true);
	});

	it('ignores a dialog that is hidden or closed, and uses the body', async () => {
		noClipboardApi();
		const exec = execCommand(true);
		document.body.innerHTML =
			'<button id="page">p</button>' +
			'<div role="dialog" aria-modal="true" style="display:none"></div>' +
			'<div role="dialog" aria-modal="true" hidden></div>' +
			'<div role="dialog" aria-modal="true" data-state="closed"></div>' +
			'<div style="display:none"><div role="dialog" aria-modal="true"></div></div>';
		document.getElementById('page')!.focus();
		expect(await copyText('secret')).toBe(true);
		expect(exec.seen).toEqual([{ value: 'secret', inDialog: false, focused: true }]);
	});

	it('takes the last open dialog when a hidden one comes after it', async () => {
		noClipboardApi();
		const exec = execCommand(true);
		document.body.innerHTML =
			'<button id="page">p</button>' +
			'<div role="dialog" aria-modal="true" id="open"></div>' +
			'<div role="dialog" aria-modal="true" style="display:none" id="hidden"></div>';
		document.getElementById('page')!.focus();
		const hosts: (Element | null)[] = [];
		const original = document.execCommand;
		Object.defineProperty(document, 'execCommand', {
			value: (command: string) => {
				hosts.push(document.activeElement?.parentElement ?? null);
				return original.call(document, command);
			},
			configurable: true
		});
		expect(await copyText('secret')).toBe(true);
		expect(hosts[0]).toBe(document.getElementById('open'));
		expect(exec.seen[0]?.inDialog).toBe(true);
	});

	it('gives the hidden field a 16px font so that Safari on iOS does not zoom', async () => {
		noClipboardApi();
		let size = '';
		Object.defineProperty(document, 'execCommand', {
			value: () => {
				size = (document.activeElement as HTMLElement).style.fontSize;
				return true;
			},
			configurable: true
		});
		await copyText('x');
		expect(size).toBe('16px');
	});
});
