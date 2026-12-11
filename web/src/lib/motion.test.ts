import { afterEach, describe, expect, it, vi } from 'vitest';
import { fadeMs } from '#lib/history/motion.ts';
import { pageTransition, prefersReducedMotion, type PageNavigation } from '#lib/motion.ts';

/** `matchMedia` as a browser answers it when the person asked (or not) for less motion. */
function stubReducedMotion(reduce: boolean): void {
	vi.stubGlobal('window', {
		matchMedia: (query: string) => ({
			matches: reduce && query === '(prefers-reduced-motion: reduce)'
		})
	});
}

function navigation(from: string, to: string, complete: Promise<unknown> = Promise.resolve()) {
	return {
		from: { url: new URL(from, 'http://orrby.test') },
		to: { url: new URL(to, 'http://orrby.test') },
		complete
	} satisfies PageNavigation;
}

/** A document whose View Transitions API runs the update callback and ends on demand. */
function fakeDocument() {
	const root = { dataset: {} as Record<string, string | undefined> };
	let end!: () => void;
	const finished = new Promise<void>((resolve) => (end = resolve));
	const startViewTransition = vi.fn((update: () => Promise<void>) => ({
		ready: Promise.resolve(),
		updateCallbackDone: update(),
		finished
	}));
	return {
		doc: { documentElement: root, startViewTransition } as unknown as Document,
		bare: { documentElement: root } as unknown as Document,
		root,
		startViewTransition,
		end
	};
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

describe('pageTransition', () => {
	it('changes the page at once when the browser has no View Transitions API', () => {
		stubReducedMotion(false);
		const { bare, root } = fakeDocument();
		expect(pageTransition(navigation('/files', '/trash'), bare)).toBeUndefined();
		expect(root.dataset.vt).toBeUndefined();
	});

	it('plays nothing when the person asked for less motion', () => {
		stubReducedMotion(true);
		const { doc, root, startViewTransition } = fakeDocument();
		expect(pageTransition(navigation('/files', '/trash'), doc)).toBeUndefined();
		expect(startViewTransition).not.toHaveBeenCalled();
		expect(root.dataset.vt).toBeUndefined();
	});

	it('plays nothing when only the query changes (typing in a search)', () => {
		stubReducedMotion(false);
		const { doc, startViewTransition } = fakeDocument();
		expect(pageTransition(navigation('/files?q=a', '/files?q=ab'), doc)).toBeUndefined();
		expect(startViewTransition).not.toHaveBeenCalled();
	});

	it('cross-fades two pages, marks the document while it plays and clears the mark', async () => {
		stubReducedMotion(false);
		const { doc, root, startViewTransition, end } = fakeDocument();
		const done = pageTransition(navigation('/files', '/trash'), doc);
		expect(startViewTransition).toHaveBeenCalledOnce();
		expect(root.dataset.vt).toBe('page');
		// SvelteKit is released once the old page is captured; it waits for nothing else.
		await expect(done).resolves.toBeUndefined();
		expect(root.dataset.vt).toBe('page');
		end();
		await Promise.resolve();
		await Promise.resolve();
		expect(root.dataset.vt).toBeUndefined();
	});

	it('does not break the navigation when the transition cannot start', async () => {
		stubReducedMotion(false);
		const { root } = fakeDocument();
		const doc = {
			documentElement: root,
			startViewTransition: () => {
				throw new Error('not allowed now');
			}
		} as unknown as Document;
		await expect(pageTransition(navigation('/files', '/trash'), doc)).resolves.toBeUndefined();
		expect(root.dataset.vt).toBeUndefined();
	});
});
