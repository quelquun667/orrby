import { createRawSnippet, flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate } from '$app/navigation';
import AddMenu from './AddMenu.svelte';
import Deferred from './Deferred.svelte';
import SendMenu from './SendMenu.svelte';
import UserMenu from './UserMenu.svelte';

/*
 * The menu buttons are on the first screen, their menus (bits-ui) are not:
 * the code comes after the first paint. Until then each is a plain button,
 * and pressing it fetches the menu at once and opens it on arrival.
 */

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

const menu = () => document.querySelector<HTMLElement>('[role="menu"]');
const items = () => [...document.querySelectorAll('[role="menuitem"]')];

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

function show(component: Component<never>, props: object = {}): HTMLButtonElement {
	mounted.push(mount(component as Component<object>, { target: document.body, props }));
	return document.querySelector('button') as HTMLButtonElement;
}

describe('menus loaded after the first screen', () => {
	it('shows the send menu button first, opens the menu when pressed before the code is there', async () => {
		const button = show(SendMenu);
		expect(button.getAttribute('aria-haspopup')).toBe('menu');
		expect(button.getAttribute('aria-expanded')).toBe('false');
		expect(menu()).toBeNull();

		button.click();
		await vi.waitFor(() => expect(menu()).not.toBeNull(), { timeout: 5000 });
		expect(items()).toHaveLength(2);
	});

	it('keeps the send menu button disabled and described while it is a plain button', () => {
		const button = show(SendMenu, { disabled: true, describedby: 'why' });
		expect(button.disabled).toBe(true);
		expect(button.getAttribute('aria-describedby')).toBe('why');
	});

	it('opens the user menu pressed before its code is there, with the theme and language groups', async () => {
		const button = show(UserMenu);
		expect(button.getAttribute('aria-label')).not.toBe('');
		expect(menu()).toBeNull();

		button.click();
		await vi.waitFor(() => expect(menu()).not.toBeNull(), { timeout: 5000 });
		expect(document.querySelectorAll('[role="menuitemradio"]').length).toBeGreaterThanOrEqual(
			5
		);
		expect(items().length).toBeGreaterThanOrEqual(3);
	});

	it('opens the phone add menu pressed before its code is there', async () => {
		const button = show(AddMenu);
		expect(menu()).toBeNull();
		button.click();
		await vi.waitFor(() => expect(menu()).not.toBeNull(), { timeout: 5000 });
		expect(items().length).toBeGreaterThanOrEqual(2);
	});

	it('does not open by itself when the code arrives with nobody having asked', async () => {
		show(UserMenu);
		// The real button replaces the stand-in once the code is there (it has the menu's state).
		await vi.waitFor(
			() => expect(document.querySelector('button[data-state]')).not.toBeNull(),
			{
				timeout: 5000
			}
		);
		await settle();
		expect(menu()).toBeNull();
		expect(document.querySelectorAll('button')).toHaveLength(1);
		const trigger = document.querySelector('button') as HTMLButtonElement;
		trigger.dispatchEvent(
			new PointerEvent('pointerdown', { button: 0, ctrlKey: false, bubbles: true })
		);
		await vi.waitFor(() => expect(menu()).not.toBeNull());
	});

	it('forgets a press whose code could not be fetched: the part does not open by itself when it arrives later', async () => {
		vi.useFakeTimers();
		try {
			const seen: unknown[] = [];
			const Part = ((_anchor: unknown, props: { openOnMount?: boolean }) => {
				seen.push(props.openOnMount ?? false);
			}) as unknown as Component;
			let attempts = 0;
			const load = vi.fn(() => {
				attempts += 1;
				return attempts === 1
					? Promise.reject(new Error('offline'))
					: Promise.resolve({ default: Part });
			});
			const fallback = createRawSnippet<[() => void]>((ask) => ({
				render: () => '<button id="ask">ask</button>',
				setup: (el) => el.addEventListener('click', () => ask()())
			}));
			mounted.push(mount(Deferred, { target: document.body, props: { load, fallback } }));
			(document.getElementById('ask') as HTMLButtonElement).click();
			await vi.advanceTimersByTimeAsync(0);
			expect(load).toHaveBeenCalledTimes(1);
			expect(seen).toEqual([]);

			// The retry (10 s later) succeeds: the part is there, not opened.
			await vi.advanceTimersByTimeAsync(10_000);
			expect(load).toHaveBeenCalledTimes(2);
			expect(seen).toEqual([false]);
		} finally {
			vi.useRealTimers();
		}
	});

	it('opens a part pressed before its code is there: it is given openOnMount', async () => {
		const seen: unknown[] = [];
		const Part = ((_anchor: unknown, props: { openOnMount?: boolean }) => {
			seen.push(props.openOnMount ?? false);
		}) as unknown as Component;
		const load = vi.fn(() => Promise.resolve({ default: Part }));
		const fallback = createRawSnippet<[() => void]>((ask) => ({
			render: () => '<button id="ask">ask</button>',
			setup: (el) => el.addEventListener('click', () => ask()())
		}));
		mounted.push(mount(Deferred, { target: document.body, props: { load, fallback } }));
		(document.getElementById('ask') as HTMLButtonElement).click();
		await settle();
		expect(seen).toEqual([true]);
		expect(document.getElementById('ask')).toBeNull();
	});

	it.each([
		['send', SendMenu, 'ArrowDown'],
		['user', UserMenu, 'ArrowDown'],
		['add', AddMenu, 'ArrowDown'],
		['send', SendMenu, 'ArrowUp'],
		['user', UserMenu, 'ArrowUp'],
		['add', AddMenu, 'ArrowUp']
	])(
		'opens the %s menu pressed with %s before its code is there',
		async (_name, component, key) => {
			const button = show(component);
			expect(menu()).toBeNull();
			const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true });
			button.dispatchEvent(event);
			// Like the real button: the key opens the menu, the page does not scroll.
			expect(event.defaultPrevented).toBe(true);
			await vi.waitFor(() => expect(menu()).not.toBeNull(), { timeout: 5000 });
			expect(items().length).toBeGreaterThanOrEqual(2);
		}
	);

	it('leaves the other keys to the stand-in button', async () => {
		const button = show(UserMenu);
		const event = new KeyboardEvent('keydown', { key: 'a', bubbles: true, cancelable: true });
		button.dispatchEvent(event);
		expect(event.defaultPrevented).toBe(false);
		await settle();
		expect(menu()).toBeNull();
	});

	it('marks the real button expanded once the menu is loaded and open', async () => {
		const button = show(UserMenu);
		expect(button.getAttribute('aria-expanded')).toBe('false');
		button.click();
		await vi.waitFor(() => expect(menu()).not.toBeNull(), { timeout: 5000 });
		const trigger = document.querySelector('button[data-state]') as HTMLButtonElement;
		expect(trigger.getAttribute('aria-expanded')).toBe('true');
		expect(trigger.getAttribute('aria-haspopup')).toBe('menu');
	});

	describe('a press that is forgotten before the code arrives', () => {
		function slowPart() {
			const seen: unknown[] = [];
			const Part = ((_anchor: unknown, props: { openOnMount?: boolean }) => {
				seen.push(props.openOnMount ?? false);
			}) as unknown as Component;
			let arrive: () => void = () => {};
			const load = vi.fn(
				() =>
					new Promise<{ default: Component }>((resolve) => {
						arrive = () => resolve({ default: Part });
					})
			);
			const fallback = createRawSnippet<[(event?: Event) => void]>((ask) => ({
				render: () => '<div><button id="ask">ask</button><p id="elsewhere">text</p></div>',
				setup: (el) =>
					el.querySelector('#ask')!.addEventListener('click', (event) => ask()(event))
			}));
			mounted.push(mount(Deferred, { target: document.body, props: { load, fallback } }));
			return { seen, load, arrive: () => arrive() };
		}
		const press = (id: string) =>
			document
				.getElementById(id)!
				.dispatchEvent(new PointerEvent('pointerdown', { button: 0, bubbles: true }));

		it('does not open when the person pressed elsewhere meanwhile', async () => {
			const { seen, load, arrive } = slowPart();
			(document.getElementById('ask') as HTMLButtonElement).click();
			await settle();
			expect(load).toHaveBeenCalledTimes(1);
			press('elsewhere');
			await settle();
			arrive();
			await settle();
			expect(seen).toEqual([false]);
		});

		it('still opens when the pressing goes on on the button itself', async () => {
			const { seen, arrive } = slowPart();
			(document.getElementById('ask') as HTMLButtonElement).click();
			await settle();
			press('ask');
			await settle();
			arrive();
			await settle();
			expect(seen).toEqual([true]);
		});

		it('does not open when the person went to another page meanwhile', async () => {
			const { seen, arrive } = slowPart();
			(document.getElementById('ask') as HTMLButtonElement).click();
			await settle();
			const leaving = vi.mocked(beforeNavigate).mock.calls.at(-1)?.[0];
			expect(leaving).toBeTypeOf('function');
			(leaving as () => void)();
			await settle();
			arrive();
			await settle();
			expect(seen).toEqual([false]);
		});
	});
});
