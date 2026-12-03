import { flushSync } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { activity } from '#lib/tasks/activity.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { ConvertError, type ConvertApi, type ConvertOffer } from './client.ts';
import { openConvertDialog } from './open.ts';

/*
 * The "Convert..." dialog: the formats the server offers, the size of a
 * picture, the request it sends, and what it says when the request is refused.
 */

const offer = (id: string, needsSize = false, resize = true): ConvertOffer => ({
	id,
	family: 'image',
	ext: `.${id.split('.')[1]}`,
	resize,
	needsSize
});

const PICTURE = [offer('image.jpg', true), offer('image.png'), offer('image.webp')];

function fakeApi(lists: Record<string, ConvertOffer[]>) {
	return {
		offers: vi.fn(async (id: string) => lists[id] ?? []),
		convert: vi.fn(async (input: { nodes: string[] }) =>
			input.nodes.map((node, index) => ({ node, task: index + 1 }))
		)
	} satisfies ConvertApi;
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

const dialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const radios = () => [...document.querySelectorAll<HTMLInputElement>('input[type="radio"]')];
const submit = () => document.querySelector<HTMLButtonElement>('button[type="submit"]')!;
const checkbox = () => document.querySelector<HTMLInputElement>('input[type="checkbox"]');
const size = () => document.querySelector<HTMLInputElement>('#convert-size');

async function open(entries: { id: string; name: string }[], api: ConvertApi) {
	const done = openConvertDialog(entries, api);
	await settle();
	return done;
}

function press(target: Element, key: string) {
	target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
}

beforeEach(() => {
	vi.spyOn(toast, 'success').mockImplementation(() => 1);
	vi.spyOn(activity, 'announce').mockImplementation(() => {});
});

afterEach(() => {
	vi.restoreAllMocks();
	document.body.innerHTML = '';
});

describe('the Convert dialog', () => {
	it('names the file, asks the server for its offers and puts the focus on the first format', async () => {
		const api = fakeApi({ p1: PICTURE });
		void open([{ id: 'p1', name: 'photo.jpg' }], api);
		await settle();
		expect(dialog()?.textContent).toContain(m.convert_title({ name: 'photo.jpg' }));
		expect(api.offers).toHaveBeenCalledWith('p1');
		expect(radios().map((r) => r.value)).toEqual(['image.jpg', 'image.png', 'image.webp']);
		expect(radios()[0].checked).toBe(true);
		expect(document.activeElement).toBe(radios()[0]);
	});

	it('closes on Escape and gives the focus back to what had it', async () => {
		const opener = document.createElement('button');
		document.body.append(opener);
		opener.focus();
		void open([{ id: 'p1', name: 'photo.jpg' }], fakeApi({ p1: PICTURE }));
		await settle();
		expect(dialog()).not.toBeNull();
		press(document.activeElement!, 'Escape');
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});

	it('sends the format chosen when Enter is pressed in the dialog, without a size when none is asked', async () => {
		const api = fakeApi({ p1: PICTURE });
		const done = open([{ id: 'p1', name: 'photo.jpg' }], api);
		await settle();
		// WebP, then Enter: the form is submitted.
		radios()[2].click();
		flushSync();
		expect(checkbox()?.checked).toBe(false);
		expect(size()).toBeNull();
		document.querySelector('form')!.requestSubmit();
		await settle();
		expect(api.convert).toHaveBeenCalledTimes(1);
		expect(api.convert).toHaveBeenCalledWith({ nodes: ['p1'], action: 'image.webp' });
		expect(toast.success).toHaveBeenCalledWith(m.convert_started());
		expect(activity.announce).toHaveBeenCalledTimes(1);
		expect(dialog()).toBeNull();
		await done;
	});

	it('sends the size when the picture is to be reduced, starting from a sensible one', async () => {
		const api = fakeApi({ p1: PICTURE });
		void open([{ id: 'p1', name: 'photo.jpg' }], api);
		await settle();
		radios()[2].click();
		flushSync();
		checkbox()!.click();
		flushSync();
		expect(size()!.value).toBe('1600');
		size()!.value = '800';
		size()!.dispatchEvent(new Event('input', { bubbles: true }));
		document.querySelector('form')!.requestSubmit();
		await settle();
		expect(api.convert).toHaveBeenCalledWith({
			nodes: ['p1'],
			action: 'image.webp',
			maxSide: 800
		});
	});

	it('forces a size when the format is the file one, and refuses a size out of bounds', async () => {
		const api = fakeApi({ p1: PICTURE });
		void open([{ id: 'p1', name: 'photo.jpg' }], api);
		await settle();
		// JPG on a JPG: nothing to do without a size.
		expect(radios()[0].value).toBe('image.jpg');
		expect(checkbox()!.checked).toBe(true);
		expect(checkbox()!.disabled).toBe(true);
		expect(dialog()!.textContent).toContain(m.convert_resize_forced());
		size()!.value = '99999';
		size()!.dispatchEvent(new Event('input', { bubbles: true }));
		document.querySelector('form')!.requestSubmit();
		await settle();
		expect(api.convert).not.toHaveBeenCalled();
		expect(dialog()!.textContent).toContain(m.convert_size_range({ min: 16, max: 8192 }));
		expect(size()!.getAttribute('aria-invalid')).toBe('true');
		expect(dialog()).not.toBeNull();
	});

	it('has no size for a video', async () => {
		const video = [{ ...offer('video.mp4', false, false), family: 'video' as const }];
		void open([{ id: 'v1', name: 'clip.mov' }], fakeApi({ v1: video }));
		await settle();
		expect(radios().map((r) => r.value)).toEqual(['video.mp4']);
		expect(checkbox()).toBeNull();
		expect(size()).toBeNull();
	});

	it('offers a selection only what every file can be given', async () => {
		const api = fakeApi({
			a: [offer('image.png'), offer('image.webp')],
			b: [offer('image.jpg'), offer('image.webp')]
		});
		void open(
			[
				{ id: 'a', name: 'a.jpg' },
				{ id: 'b', name: 'b.png' }
			],
			api
		);
		await settle();
		expect(dialog()?.textContent).toContain(m.convert_title_many({ count: 2 }));
		expect(radios().map((r) => r.value)).toEqual(['image.webp']);
	});

	it('says so when nothing fits, and cannot start', async () => {
		void open([{ id: 'x', name: 'notes.pdf' }], fakeApi({ x: [] }));
		await settle();
		expect(dialog()?.textContent).toContain(m.convert_none());
		expect(radios()).toEqual([]);
		expect(submit().disabled).toBe(true);
	});

	it('says so when the offers cannot be loaded, and tries again', async () => {
		const api = fakeApi({ p1: PICTURE });
		api.offers.mockRejectedValueOnce(new ConvertError(0, 'network', 'x'));
		void open([{ id: 'p1', name: 'photo.jpg' }], api);
		await settle();
		expect(dialog()?.textContent).toContain(m.convert_load_failed());
		[...dialog()!.querySelectorAll('button')]
			.find((b) => b.textContent?.includes(m.action_retry()))!
			.click();
		await settle();
		expect(radios()).toHaveLength(3);
	});

	it('shows a refusal in the dialog and stays open, naming the file of a selection', async () => {
		const api = fakeApi({ a: [offer('image.webp')], b: [offer('image.webp')] });
		api.convert.mockRejectedValueOnce(new ConvertError(413, 'too_large', 'big', 'b'));
		void open(
			[
				{ id: 'a', name: 'a.jpg' },
				{ id: 'b', name: 'huge.png' }
			],
			api
		);
		await settle();
		document.querySelector('form')!.requestSubmit();
		await settle();
		expect(dialog()).not.toBeNull();
		const alert = dialog()!.querySelector('[role="alert"]');
		expect(alert?.textContent).toBe(
			m.convert_failed_for({ name: 'huge.png', reason: m.activity_error_too_large() })
		);
		expect(activity.announce).not.toHaveBeenCalled();
		// Not stuck: it can be sent again.
		expect(submit().disabled).toBe(false);
	});

	it('says a mixed selection is refused', async () => {
		const api = fakeApi({ a: [offer('image.webp')] });
		api.convert.mockRejectedValueOnce(new ConvertError(422, 'mixed', 'x'));
		void open([{ id: 'a', name: 'a.jpg' }], api);
		await settle();
		document.querySelector('form')!.requestSubmit();
		await settle();
		expect(dialog()!.querySelector('[role="alert"]')?.textContent).toBe(
			m.activity_error_mixed()
		);
	});

	it('refuses more files than a request takes, before asking the server anything', async () => {
		const api = fakeApi({});
		const many = Array.from({ length: 101 }, (_, i) => ({ id: `f${i}`, name: `f${i}.jpg` }));
		void open(many, api);
		await settle();
		expect(dialog()?.textContent).toContain(m.convert_too_many({ max: 100 }));
		expect(api.offers).not.toHaveBeenCalled();
		expect(submit().disabled).toBe(true);
	});
});
