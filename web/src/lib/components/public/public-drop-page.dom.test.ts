import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from '#lib/upload/engine.ts';
import { classifyFailure } from '#lib/upload/failure.ts';
import PublicDropPage from './PublicDropPage.svelte';
import PublicLinkPage from './PublicLinkPage.svelte';

/*
 * The visitor's page of a drop link: what it shows (the folder's name and
 * nothing of its content), what it sends and how it says that a file was
 * refused or lost. The bytes are a fake engine's: the tus client has its own tests.
 */

interface Upload {
	job: EngineJob;
	events: EngineEvents;
	cancelled: boolean;
}

class FakeEngine implements UploadEngine {
	uploads: Upload[] = [];
	create(job: EngineJob, events: EngineEvents): EngineHandle {
		const upload: Upload = { job, events, cancelled: false };
		this.uploads.push(upload);
		return {
			start: () => {},
			pause: () => {},
			cancel: async () => {
				upload.cancelled = true;
			}
		};
	}
	named(name: string): Upload {
		const found = this.uploads.filter((u) => u.job.filename === name).at(-1);
		if (!found) throw new Error(`no upload named ${name}`);
		return found;
	}
}

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function show(
	props: { maxFileBytes?: number | null; filesLeft?: number | null } = {},
	engine = new FakeEngine()
) {
	mounted.push(
		mount(PublicDropPage, {
			target: document.body,
			props: {
				token: 'tok',
				folderName: 'Homework',
				maxFileBytes: props.maxFileBytes ?? null,
				filesLeft: props.filesLeft ?? null,
				engine
			}
		})
	);
	await settle();
	return engine;
}

const text = () => document.body.textContent ?? '';
const rows = () => [...document.querySelectorAll<HTMLElement>('[data-testid="public-drop-row"]')];

async function choose(...files: File[]) {
	const input = document.querySelector<HTMLInputElement>('[data-testid="public-drop-input"]')!;
	Object.defineProperty(input, 'files', { value: files, configurable: true });
	input.dispatchEvent(new Event('change', { bubbles: true }));
	await settle();
}

async function typeName(value: string) {
	const field = document.getElementById('public-drop-name') as HTMLInputElement;
	field.value = value;
	field.dispatchEvent(new Event('input', { bubbles: true }));
	await settle();
}

const file = (name: string, size = 1000) => new File([new Uint8Array(size)], name);

describe('what the visitor sees', () => {
	it('shows the folder name, the limits and the way to choose files, nothing else', async () => {
		await show({ maxFileBytes: 5 * 1024 * 1024, filesLeft: 3 });
		expect(document.querySelector('h1')?.textContent).toContain('Homework');
		expect(text()).toMatch(/Largest file: 5(\.0)?\sMB/);
		expect(document.querySelector('[data-testid="public-drop-left"]')?.textContent).toBe(
			'3 files left'
		);
		expect(document.querySelector('[data-testid="public-drop-input"]')).not.toBeNull();
		expect(rows()).toHaveLength(0);
		// No list of the folder, no download: a drop link gives nothing back.
		expect(document.querySelector('a[download]')).toBeNull();
		expect(document.querySelector('[aria-label="Folder content"]')).toBeNull();
	});

	it('shows no limit when the link has none', async () => {
		await show();
		expect(text()).not.toContain('Largest file');
		expect(document.querySelector('[data-testid="public-drop-left"]')).toBeNull();
	});

	it('says there is no room when the link has nothing left to receive', async () => {
		await show({ filesLeft: 0 });
		expect(text()).toContain('This link cannot receive any more files.');
		expect(document.querySelector('[data-testid="public-drop-input"]')).toBeNull();
	});
});

describe('the optional name', () => {
	it('is trimmed and sent with each file when given', async () => {
		const engine = await show();
		await typeName('  Alex  ');
		await choose(file('a.txt'));
		expect(engine.named('a.txt').job.drop?.uploaderName).toBe('Alex');
	});

	it('is limited to 80 characters, not 80 UTF-16 units: an emoji is never cut in two', async () => {
		const engine = await show();
		const field = document.getElementById('public-drop-name') as HTMLInputElement;
		// 79 letters, then an emoji (two UTF-16 units) as the 80th character, then more.
		const name = 'a'.repeat(79) + '\u{1F600}' + 'bcd';
		await typeName(name);
		// The field itself stops at 80 characters, counting the emoji once.
		expect(Array.from(field.value)).toHaveLength(80);
		expect(field.value.endsWith('\u{1F600}')).toBe(true);
		await choose(file('a.txt'));
		const sent = engine.named('a.txt').job.drop?.uploaderName ?? '';
		expect(Array.from(sent)).toHaveLength(80);
		// No half of a pair: the tus metadata encoding (encodeURIComponent) must not throw.
		expect(() => encodeURIComponent(sent)).not.toThrow();
		expect(sent.endsWith('\u{1F600}')).toBe(true);
	});

	it('is cut by characters when the emoji straddles the limit, with no stray half', async () => {
		const engine = await show();
		// 79 letters and 3 emoji: the 81st character is cut, the 80th kept whole.
		await typeName('a'.repeat(79) + '\u{1F600}\u{1F601}\u{1F602}');
		await choose(file('a.txt'));
		const sent = engine.named('a.txt').job.drop?.uploaderName ?? '';
		expect(sent).toBe('a'.repeat(79) + '\u{1F600}');
		expect(() => encodeURIComponent(sent)).not.toThrow();
	});

	it('can be left empty: the file is sent without a name', async () => {
		const engine = await show();
		await choose(file('a.txt'));
		expect(engine.named('a.txt').job.drop).toEqual({
			endpoint: api.publicUploadEndpoint('tok'),
			uploaderName: ''
		});
	});
});

describe('the files of the visitor', () => {
	it('shows the progress of each, then that it was sent', async () => {
		const engine = await show();
		await choose(file('a.txt', 1000), file('b.txt', 2000));
		expect(rows()).toHaveLength(2);
		engine.named('a.txt').events.onProgress(500, 1000);
		await settle();
		expect(rows()[0].textContent).toContain('Sending, 50%');
		expect(rows()[0].querySelector('[role="progressbar"]')).not.toBeNull();
		engine.named('a.txt').events.onDone(null);
		await settle();
		expect(rows()[0].textContent).toContain('Sent');
		expect(rows()[0].dataset.status).toBe('done');
	});

	it('says the connection is being retried, then that the server is finishing', async () => {
		const engine = await show();
		await choose(file('a.txt'));
		engine.named('a.txt').events.onRetrying();
		await settle();
		expect(rows()[0].textContent).toContain('Connection lost. Trying again');
		engine.named('a.txt').events.onProgress(1000, 1000);
		engine.named('a.txt').events.onFinalizing?.();
		await settle();
		expect(rows()[0].textContent).toContain('Finishing');
	});

	it('starts a failed file again and cancels another', async () => {
		const engine = await show();
		await choose(file('a.txt'), file('b.txt'));
		engine.named('a.txt').events.onError(classifyFailure(0, 'network'));
		await settle();
		expect(rows()[0].textContent).toContain('The connection was lost');
		(
			document.querySelector('[aria-label="Try sending a.txt again"]') as HTMLButtonElement
		).click();
		await settle();
		expect(engine.uploads.filter((u) => u.job.filename === 'a.txt')).toHaveLength(2);
		expect(rows()[0].dataset.status).toBe('running');
		(
			document.querySelector(
				'[aria-label="Cancel the sending of b.txt"]'
			) as HTMLButtonElement
		).click();
		await settle();
		expect(engine.named('b.txt').cancelled).toBe(true);
		expect(rows()).toHaveLength(1);
	});
});

describe('the errors, in plain words', () => {
	it('a file over the limit is refused before it is sent, without a retry', async () => {
		const engine = await show({ maxFileBytes: 1500 });
		await choose(file('big.bin', 2000));
		expect(engine.uploads).toHaveLength(0);
		expect(rows()[0].textContent).toContain('This file is too big for this link.');
		expect(document.querySelector('[aria-label^="Try sending"]')).toBeNull();
		expect(
			document.querySelector('[aria-label="Remove big.bin from the list"]')
		).not.toBeNull();
	});

	it('the server refusing the size, the room or the pace says so', async () => {
		const engine = await show();
		await choose(file('a'), file('b'), file('c'));
		engine.named('a').events.onError(classifyFailure(413, 'too_large'));
		engine.named('b').events.onError(classifyFailure(413, 'quota_exceeded'));
		engine.named('c').events.onError(classifyFailure(429, 'rate_limited'));
		await settle();
		const [a, b, c] = rows().map((r) => r.textContent);
		expect(a).toContain('too big');
		expect(b).toContain('There is no room left');
		expect(c).toContain('Too many files were sent in a short time');
	});

	it('a link that stops on the way says so once, stops the page and leaves what arrived', async () => {
		const engine = await show();
		await choose(file('a'), file('b'), file('c'), file('d'));
		engine.named('a').events.onDone(null);
		engine.named('b').events.onError(classifyFailure(404, 'link_unavailable'));
		await settle();
		expect(document.querySelector('[data-testid="public-drop-gone"]')?.textContent).toContain(
			'This link no longer works'
		);
		expect(document.querySelector('[data-testid="public-drop-input"]')).toBeNull();
		expect(rows()[0].textContent).toContain('Sent');
		expect(rows()[1].textContent).toContain('this file was not sent');
		expect(document.querySelector('[aria-label^="Try sending"]')).toBeNull();
	});

	it('an upload the server forgot is started over from the beginning', async () => {
		const engine = await show();
		await choose(file('a'));
		engine.named('a').events.onError(classifyFailure(404, undefined, true));
		await settle();
		expect(rows()[0].textContent).toContain('interrupted for too long');
		expect(document.querySelector('[aria-label="Try sending a again"]')).not.toBeNull();
	});
});

describe('too many sends (429)', () => {
	it('keeps "Try again" off for the Retry-After time, then gives it back', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		try {
			const engine = await show();
			await choose(file('a'));
			engine.named('a').events.onError(classifyFailure(429, 'rate_limited', false, '90'));
			await settle();
			const retry = () =>
				document.querySelector<HTMLButtonElement>('[aria-label="Try sending a again"]')!;
			expect(retry().disabled).toBe(true);
			retry().click();
			await settle();
			expect(engine.uploads).toHaveLength(1);
			vi.advanceTimersByTime(89_000);
			await settle();
			expect(retry().disabled).toBe(true);
			vi.advanceTimersByTime(2_000);
			await settle();
			expect(retry().disabled).toBe(false);
			retry().click();
			await settle();
			expect(engine.uploads).toHaveLength(2);
		} finally {
			vi.useRealTimers();
		}
	});

	it('waits 30 seconds when the server gave no Retry-After', async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		try {
			const engine = await show();
			await choose(file('a'));
			engine.named('a').events.onError(classifyFailure(429, 'rate_limited'));
			await settle();
			const retry = () =>
				document.querySelector<HTMLButtonElement>('[aria-label="Try sending a again"]')!;
			vi.advanceTimersByTime(29_000);
			await settle();
			expect(retry().disabled).toBe(true);
			vi.advanceTimersByTime(2_000);
			await settle();
			expect(retry().disabled).toBe(false);
		} finally {
			vi.useRealTimers();
		}
	});
});

describe('the keyboard', () => {
	it('reaches "Choose files" by Tab, and the hidden file field is neither tabbable nor announced', async () => {
		await show();
		const tabbables = [
			...document.querySelectorAll<HTMLElement>(
				'button:not([disabled]), input:not([disabled]):not([tabindex="-1"]), [href]'
			)
		];
		// The name field first, then the button that opens the picker.
		expect(tabbables.map((el) => el.id || el.textContent?.trim())).toEqual([
			'public-drop-name',
			'Choose files'
		]);
		const input = document.querySelector<HTMLInputElement>(
			'[data-testid="public-drop-input"]'
		)!;
		expect(input.getAttribute('aria-hidden')).toBe('true');
		expect(input.hasAttribute('aria-label')).toBe(false);
		expect(input.tabIndex).toBe(-1);
		const choose = tabbables[1] as HTMLButtonElement;
		choose.focus();
		expect(document.activeElement).toBe(choose);
		expect(choose.type).toBe('button');
	});

	it('opens the picker from the button, which a keyboard Enter or Space clicks', async () => {
		await show();
		const input = document.querySelector<HTMLInputElement>(
			'[data-testid="public-drop-input"]'
		)!;
		const opened = vi.spyOn(input, 'click').mockImplementation(() => {});
		const button = [...document.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === 'Choose files'
		)!;
		button.focus();
		// jsdom has no default action for Enter: what a browser does on Enter or Space is a click.
		button.click();
		expect(opened).toHaveBeenCalledTimes(1);
	});
});

describe('a link that stopped, once the rows are closed', () => {
	it('keeps the zone away after the visitor closes the failed rows', async () => {
		const engine = await show();
		await choose(file('a'), file('b'));
		engine.named('a').events.onError(classifyFailure(404, 'link_unavailable', true));
		await settle();
		expect(document.querySelector('[data-testid="public-drop-gone"]')).not.toBeNull();
		while (rows().length > 0) {
			(
				rows()[0].querySelector(
					'[aria-label^="Remove"], [aria-label^="Cancel"]'
				) as HTMLButtonElement
			).click();
			await settle();
		}
		expect(rows()).toHaveLength(0);
		expect(document.querySelector('[data-testid="public-drop-gone"]')).not.toBeNull();
		expect(document.querySelector('[data-testid="public-drop-input"]')).toBeNull();
		expect(document.querySelector('[data-testid="public-drop-zone"]')).toBeNull();
	});
});

describe('through the page of the link', () => {
	it('a drop link opens this page, with its limits and only the folder name', async () => {
		vi.spyOn(api, 'publicLink').mockResolvedValue({
			passwordRequired: false,
			kind: 'drop',
			folderName: 'Homework',
			maxFileBytes: null,
			filesLeft: 2,
			expiresAt: null
		});
		const children = vi.spyOn(api, 'publicChildren');
		mounted.push(mount(PublicLinkPage, { target: document.body, props: { token: 'tok' } }));
		await settle();
		await settle();
		expect(document.querySelector('[data-testid="public-drop"]')).not.toBeNull();
		expect(document.querySelector('h1')?.textContent).toContain('Homework');
		expect(text()).toContain('2 files left');
		expect(children).not.toHaveBeenCalled();
	});

	it('a link that no longer works shows the neutral page, not the drop page', async () => {
		vi.spyOn(api, 'publicLink').mockRejectedValue(
			new ApiError(404, 'link_unavailable', 'gone')
		);
		mounted.push(mount(PublicLinkPage, { target: document.body, props: { token: 'tok' } }));
		await settle();
		expect(document.querySelector('[data-testid="public-unavailable"]')).not.toBeNull();
		expect(document.querySelector('[data-testid="public-drop"]')).toBeNull();
	});
});
