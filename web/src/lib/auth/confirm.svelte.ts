import { untrack } from 'svelte';
import { onConfirmRequired } from '#lib/api/client.ts';
import type { ConfirmHow } from '#lib/api/types.ts';
import { takeConfirmReturn, type UrlParts } from '#lib/auth/confirm.ts';

/**
 * The confirmation window's state (#329). The client (`api/client.ts`) calls
 * `ask` when a request is answered 403 `confirm_required`; the window
 * (`ReauthDialog.svelte`, mounted once in the app shell) shows `how`, and
 * `settle` gives the outcome to every request that waits. Requests refused
 * together (two saves at once) share one window.
 */
class Confirmation {
	/** What the open window asks; null when it is closed. */
	how = $state.raw<ConfirmHow | null>(null);
	/** What had the focus when the window opened, to give it back on close. */
	opener: HTMLElement | null = null;
	/** The last control that had the focus (never `body`): the button of a request that disables itself leaves `body` as the active element. */
	#lastFocused: HTMLElement | null = null;

	constructor() {
		if (typeof document === 'undefined') return;
		document.addEventListener('focusin', (event) => {
			const target = event.target;
			// What is inside the window itself is not what the window must give the focus back to.
			if (
				target instanceof HTMLElement &&
				target !== document.body &&
				!target.closest('[data-reauth]')
			)
				this.#lastFocused = target;
		});
	}
	#waiting: Array<(confirmed: boolean) => void> = [];

	/** Opens the window (or joins the one open); true once confirmed, false when given up. */
	ask(how: ConfirmHow): Promise<boolean> {
		if (this.how === null) {
			const active = document.activeElement;
			this.opener =
				active instanceof HTMLElement && active !== document.body
					? active
					: this.#lastFocused;
			this.how = how;
		}
		return new Promise((resolve) => this.#waiting.push(resolve));
	}

	/** The window closes with its outcome: every waiting request goes on (true) or fails as cancelled (false). */
	settle(confirmed: boolean): void {
		const waiting = this.#waiting;
		this.#waiting = [];
		this.how = null;
		for (const resolve of waiting) resolve(confirmed);
	}

	/** The account confirms the other way than the server said first: the window changes. */
	switchTo(method: ConfirmHow['method']): void {
		if (this.how) this.how = { ...this.how, method };
	}
}

export const confirmation = new Confirmation();

onConfirmRequired((how) => confirmation.ask(how));

/**
 * Back from the provider's sign-in of a confirmation (`?confirm=ok`,
 * `identity`...): says how it went once, then takes the parameter off the
 * address by a navigation that replaces the entry. Reads the address only:
 * the navigation changes it, so the effect runs a second time with nothing
 * left to do (`replaceState` kept `page.url` and read `page.state`, which it
 * renews: an endless loop, 02/12/2026). The texts load on their own.
 */
export function watchConfirmReturn(
	url: () => UrlParts,
	deps: {
		navigate: (clean: string) => void;
		show: (ok: boolean, text: string) => void;
	}
): void {
	let handled = '';
	$effect(() => {
		const address = url();
		const { value, clean } = takeConfirmReturn(address);
		if (value === null) return;
		// The same address read again (a navigation that kept it): already said.
		const key = `${address.pathname}${address.search}${address.hash}`;
		if (key === handled) return;
		handled = key;
		untrack(() => {
			deps.navigate(clean);
			void import('#lib/auth/confirm-texts.ts').then(({ confirmBackMessage }) => {
				const back = confirmBackMessage(value);
				deps.show(back.ok, back.text);
			});
		});
	});
}
