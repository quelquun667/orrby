<script lang="ts">
	import { watchConfirmReturn } from '#lib/auth/confirm.svelte.ts';
	import type { UrlParts } from '#lib/auth/confirm.ts';

	/*
	 * Stands for the app layout in the tests of the return from the provider:
	 * the address is a state that the navigation replaces, as `page.url` is.
	 * With `stuck`, the navigation leaves the address as it was (what
	 * `replaceState` did: the address stayed, only the page state changed).
	 */
	let {
		initial,
		stuck = false,
		navigate,
		show
	}: {
		initial: UrlParts;
		stuck?: boolean;
		navigate: (clean: string) => void;
		show: (ok: boolean, text: string) => void;
	} = $props();

	// svelte-ignore state_referenced_locally
	let url = $state.raw<UrlParts>(initial);

	/** The page state changes under the same address: `page.url` is read again. */
	export function touch() {
		url = { ...url };
	}
	export function address(): UrlParts {
		return url;
	}

	watchConfirmReturn(() => url, {
		navigate: (clean) => {
			navigate(clean);
			if (stuck) return;
			const cut = new URL(clean, 'http://localhost');
			url = { pathname: cut.pathname, search: cut.search, hash: cut.hash };
		},
		show: (ok, text) => show(ok, text)
	});
</script>
