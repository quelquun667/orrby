import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { FileEntry } from '#lib/files/model.ts';
import { viewer } from '#lib/preview/viewer.svelte.ts';
import MediaView from './MediaView.svelte';
import Viewer from './Viewer.svelte';

/*
 * The player of the viewer. A file served as a video can hold only sound (a
 * voice note recorded by a browser: WebM or MP4 with no picture), and the
 * arrows are the player's own while it has the focus.
 */
const entry = { id: 'f1', name: 'voice.webm', kind: 'video' } as unknown as FileEntry;

let mounted: object[] = [];
const render = (component: typeof MediaView | typeof Viewer, props: Record<string, unknown>) => {
	const instance = mount(component as typeof MediaView, {
		target: document.body,
		props: props as never
	});
	mounted.push(instance);
	flushSync();
	return instance;
};

// jsdom does not play media: the calls the component makes on leaving are no-ops.
beforeEach(() => {
	HTMLMediaElement.prototype.pause = () => {};
	HTMLMediaElement.prototype.load = () => {};
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	viewer.openId = null;
	vi.restoreAllMocks();
});

/** Makes the video element report what a browser reports once it read the header. */
function loaded(width: number, duration: number) {
	const video = document.querySelector('video') as HTMLVideoElement;
	Object.defineProperty(video, 'videoWidth', { value: width, configurable: true });
	Object.defineProperty(video, 'duration', { value: duration, configurable: true });
	video.dispatchEvent(new Event('loadedmetadata'));
	flushSync();
}

describe('a video file', () => {
	it('stays a video when it has a picture', () => {
		const onfail = vi.fn();
		render(MediaView, { entry, kind: 'video', src: '/c/f1', onfail });
		loaded(640, 6);
		expect(document.querySelector('video')).not.toBeNull();
		expect(document.querySelector('audio')).toBeNull();
		expect(onfail).not.toHaveBeenCalled();
	});

	it('plays as a sound when it has a duration but no picture', () => {
		const onfail = vi.fn();
		render(MediaView, { entry, kind: 'video', src: '/c/f1', onfail });
		loaded(0, 6);
		const audio = document.querySelector('audio');
		expect(audio).not.toBeNull();
		expect(audio?.getAttribute('src')).toBe('/c/f1');
		expect(document.querySelector('video')).toBeNull();
		expect(onfail).not.toHaveBeenCalled();
	});

	it('offers the download when it has neither a picture nor a duration', () => {
		const onfail = vi.fn();
		render(MediaView, { entry, kind: 'video', src: '/c/f1', onfail });
		loaded(0, Number.NaN);
		expect(onfail).toHaveBeenCalledExactlyOnceWith('unsupported');
		expect(document.querySelector('audio')).toBeNull();
	});
});

describe('the arrows of the viewer', () => {
	const press = (target: Element, key: string) => {
		const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
		target.dispatchEvent(event);
		return event;
	};

	function open() {
		const step = vi.spyOn(viewer, 'step').mockReturnValue(true);
		viewer.openId = 'f1';
		render(Viewer, {});
		const dialog = document.querySelector('[role="dialog"]') as HTMLElement;
		const video = document.createElement('video');
		dialog.append(video);
		return { step, dialog, video };
	}

	it('move to the neighbour file when no player has the focus', () => {
		const { step, dialog } = open();
		expect(press(dialog, 'ArrowRight').defaultPrevented).toBe(true);
		press(dialog, 'ArrowLeft');
		expect(step.mock.calls).toEqual([['next'], ['previous']]);
		press(dialog, 'PageDown');
		expect(step).toHaveBeenCalledTimes(2);
	});

	it("stay the player's own when it has the focus: Page Up and Page Down move instead", () => {
		const { step, video } = open();
		expect(press(video, 'ArrowRight').defaultPrevented).toBe(false);
		expect(press(video, 'ArrowLeft').defaultPrevented).toBe(false);
		expect(step).not.toHaveBeenCalled();
		press(video, 'PageDown');
		press(video, 'PageUp');
		expect(step.mock.calls).toEqual([['next'], ['previous']]);
	});
});
