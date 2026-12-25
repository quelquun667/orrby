import { vi } from 'vitest';

/*
 * What the component tests (*.dom.test.ts, run in jsdom) need around them:
 * the SvelteKit modules that only exist inside the framework, and the few
 * browser APIs jsdom does not have.
 */
vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: vi.fn(),
	afterNavigate: vi.fn(),
	invalidateAll: vi.fn()
}));
vi.mock('$app/paths', () => ({
	resolve: (route: string) => route,
	base: '',
	asset: (p: string) => p
}));
vi.mock('$app/state', () => ({
	page: { route: { id: '/(app)' }, url: new URL('http://localhost/') }
}));

class ResizeObserverStub {
	observe() {}
	unobserve() {}
	disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

Element.prototype.scrollIntoView ??= () => {};
// Always the stub, never jsdom's own: jsdom 31.3 (not 31.0.1) has a native `window.matchMedia` and
// evaluates `min-width: 1024px` against the default 1024px window (true), so every screen
// switched to its wide layout, which these tests were never written against. The stub says
// "no match": the narrow layout, as before.
window.matchMedia = ((query: string) => ({
	matches: false,
	media: query,
	addEventListener() {},
	removeEventListener() {},
	addListener() {},
	removeListener() {},
	dispatchEvent: () => false,
	onchange: null
})) as unknown as typeof window.matchMedia;
