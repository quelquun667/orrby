import { afterEach, describe, expect, it, vi } from 'vitest';
import { fadeMs } from '#lib/history/motion.ts';
import { fadePage, prefersReducedMotion, type PageChange } from '#lib/motion.ts';

/** `matchMedia` as a browser answers it when the person asked (or not) for less motion. */
function stubReducedMotion(reduce: boolean): void {
	vi.stubGlobal('window', {
		matchMedia: (query: string) => ({
			matches: reduce && query === '(prefers-reduced-motion: reduce)'
		})
	});
}

function change(from: string | null, to: string, type = 'link'): PageChange {
	return {
		type,
		from: from === null ? null : { url: new URL(from, 'http://orrby.test') },
		to: { url: new URL(to, 'http://orrby.test') }
	};
}

type Played = {
	keyframes: unknown;
	options: KeyframeAnimationOptions;
	cancel: ReturnType<typeof vi.fn>;
	end: () => void;
};

/** An element whose `animate` records what it was asked and can be ended by hand. */
function fakeElement() {
	const played: Played[] = [];
	const animate = vi.fn((keyframes: unknown, options: KeyframeAnimationOptions) => {
		let end!: () => void;
		const finished = new Promise<void>((resolve) => (end = resolve));
		const cancel = vi.fn();
		played.push({ keyframes, options, cancel, end });
		return { finished, cancel } as unknown as Animation;
	});
	return { element: { animate } as unknown as Element, animate, played };
}

afterEach(() => vi.unstubAllGlobals());

describe('prefers-reduced-motion', () => {
	it('is read from matchMedia', () => {
		stubReducedMotion(true);
		expect(prefersReducedMotion()).toBe(true);
		stubReducedMotion(false);
		expect(prefersReducedMotion()).toBe(false);
	});

	it('is false where the browser cannot tell', () => {
		vi.stubGlobal('window', {});
		expect(prefersReducedMotion()).toBe(false);
	});

	it('cuts the fade of the lists to nothing', () => {
		stubReducedMotion(false);
		expect(fadeMs(true)).toBeGreaterThan(0);
		stubReducedMotion(true);
		expect(fadeMs(true)).toBe(0);
	});
});

describe('fadePage', () => {
	it('plays nothing on the first display', () => {
		stubReducedMotion(false);
		const { element, animate } = fakeElement();
		expect(fadePage(element, change(null, '/files', 'enter'))).toBeNull();
		expect(fadePage(element, change('/trash', '/files', 'enter'))).toBeNull();
		expect(animate).not.toHaveBeenCalled();
	});

	it('plays nothing when only the query or the fragment changes (typing in a search)', () => {
		stubReducedMotion(false);
		const { element, animate } = fakeElement();
		expect(fadePage(element, change('/files', '/files?q=a'))).toBeNull();
		expect(fadePage(element, change('/files', '/files#x'))).toBeNull();
		expect(animate).not.toHaveBeenCalled();
	});

	it('plays nothing when the person asked for less motion', () => {
		stubReducedMotion(true);
		const { element, animate } = fakeElement();
		expect(fadePage(element, change('/files', '/trash'))).toBeNull();
		expect(animate).not.toHaveBeenCalled();
	});

	it('plays nothing where the browser cannot animate an element', () => {
		stubReducedMotion(false);
		expect(fadePage({} as unknown as Element, change('/files', '/trash'))).toBeNull();
		expect(fadePage(null, change('/files', '/trash'))).toBeNull();
	});

	it('fades the page area in, once per change of path, without waiting', () => {
		stubReducedMotion(false);
		const { element, animate, played } = fakeElement();
		expect(fadePage(element, change('/files', '/trash'))).not.toBeNull();
		expect(animate).toHaveBeenCalledTimes(1);
		expect(played[0].keyframes).toEqual([{ opacity: 0 }, { opacity: 1 }]);
		expect(played[0].options.duration).toBe(120);
		played[0].end();
	});

	it('cancels the fade still playing when the next change starts, not one that ended', async () => {
		stubReducedMotion(false);
		const { element, played } = fakeElement();
		fadePage(element, change('/files', '/trash'));
		fadePage(element, change('/trash', '/recent'));
		expect(played).toHaveLength(2);
		expect(played[0].cancel).toHaveBeenCalledTimes(1);
		expect(played[1].cancel).not.toHaveBeenCalled();
		played[1].end();
		await new Promise((resolve) => setTimeout(resolve));
		fadePage(element, change('/recent', '/files'));
		expect(played[1].cancel).not.toHaveBeenCalled();
		played[2].end();
	});
});
