<script lang="ts">
	import type { Component, Snippet } from 'svelte';
	import { beforeNavigate } from '$app/navigation';
	import { whenIdle } from '#lib/shell/idle.ts';
	import { staleVersion } from '#lib/shell/stale.svelte.ts';

	/*
	 * A part of the shell that is not needed for the first screen (a dialog,
	 * the viewer, the upload panel): its code is fetched once the page has
	 * been drawn, when the browser is idle, then it is mounted for good. Those
	 * parts read their open state from a store, so one opened before its code
	 * arrived shows as soon as it is there.
	 *
	 * A part that is on screen from the start (a menu button) gives a `fallback`:
	 * what shows until the code is there. It is handed `ask`, to call when the
	 * person uses it before: the code is fetched at once, and the loaded part
	 * gets `openOnMount` so it opens by itself. Handing `ask` the event (a click
	 * or an arrow key on the button) lets it forget the request when a press
	 * lands elsewhere before the code arrives, as the real menu would close;
	 * so does a navigation.
	 *
	 * A part that only a gesture needs (the rename and move dialogs, which bring
	 * the file actions with them) gives `onDemand`: nothing is fetched when the
	 * browser is idle, only when `now` turns true.
	 */
	type AskFn = (event?: Event) => void;

	let {
		load,
		props = {},
		fallback,
		now = false,
		onDemand = false,
		onfail
	}: {
		// eslint-disable-next-line @typescript-eslint/no-explicit-any
		load: () => Promise<{ default: Component<any> }>;
		/** What the loaded component is given. */
		props?: Record<string, unknown>;
		/** What shows until the code is there; `ask` fetches it now and opens the part on arrival. */
		fallback?: Snippet<[AskFn]>;
		/** True when the part is needed at once (a navigation was held back for it): the code is fetched now. */
		now?: boolean;
		/** True when the code is fetched only once `now` is true, not when the browser is idle. */
		onDemand?: boolean;
		/** Called each time a fetch fails, for a caller that cannot wait for the retry. */
		onfail?: () => void;
	} = $props();

	/**
	 * Fetches at the latest this long after the first paint, idle or not. Short,
	 * because on a slow CPU the main thread is hardly idle while the list draws,
	 * and a dialog asked for in that time would wait for its code.
	 */
	const IDLE_TIMEOUT_MS = 400;
	/** A fetch that failed is tried again after this long (or as soon as the network is back). */
	const RETRY_MS = 10_000;

	// eslint-disable-next-line @typescript-eslint/no-explicit-any
	let Loaded = $state<Component<any> | null>(null);
	let asked = $state(false);
	let fetchNow: (() => void) | undefined;
	// The button that asked, to tell a press on it from a press elsewhere.
	let anchor: Element | null = null;

	function ask(event?: Event): void {
		anchor = event?.currentTarget instanceof Element ? event.currentTarget : null;
		asked = true;
		fetchNow?.();
	}

	// A request is forgotten when the person goes to another page meanwhile. Only a part with a
	// `fallback` can be asked for, so only that one listens: a part without it (a dialog) leaves the
	// navigation hooks to the code around it. SvelteKit calls every hook that is registered, so
	// this one would not disturb them; it has just nothing to forget.
	// svelte-ignore state_referenced_locally
	if (fallback) {
		beforeNavigate(() => {
			asked = false;
		});
	}

	// ... or presses anywhere but the button: a menu opened by the real button
	// closes on an outside press, so one that arrives late must not open.
	$effect(() => {
		if (!asked || Loaded || !anchor) return;
		const forget = (event: PointerEvent): void => {
			if (anchor && event.target instanceof Node && anchor.contains(event.target)) return;
			asked = false;
		};
		document.addEventListener('pointerdown', forget, true);
		return () => document.removeEventListener('pointerdown', forget, true);
	});

	$effect(() => {
		let cancelled = false;
		let retry: ReturnType<typeof setTimeout> | undefined;
		const fetch = (): void => {
			// Whatever woke us (the idle callback, the network, the timer), the other
			// wake-ups are cancelled: one attempt at a time.
			clearTimeout(retry);
			window.removeEventListener('online', fetch);
			void load().then(
				(module) => {
					staleVersion.recovered();
					if (!cancelled) Loaded = module.default;
				},
				// The network dropped, or the page is out of date (a second miss says so):
				// try again when the network is back, or a little later.
				() => {
					staleVersion.report();
					if (cancelled) return;
					// The click that asked is lost: opening by itself much later would surprise.
					asked = false;
					window.addEventListener('online', fetch, { once: true });
					retry = setTimeout(fetch, RETRY_MS);
					onfail?.();
				}
			);
		};
		const cancelIdle = onDemand ? () => {} : whenIdle(fetch, IDLE_TIMEOUT_MS);
		fetchNow = () => {
			cancelIdle();
			fetch();
		};
		return () => {
			cancelled = true;
			fetchNow = undefined;
			cancelIdle();
			clearTimeout(retry);
			window.removeEventListener('online', fetch);
		};
	});

	// ... or needed from now on (declared after the effect that sets `fetchNow`).
	$effect(() => {
		if (now && !Loaded) fetchNow?.();
	});
</script>

{#if Loaded}
	<Loaded {...props} {...asked ? { openOnMount: true } : {}} />
{:else if fallback}
	{@render fallback(ask)}
{/if}
