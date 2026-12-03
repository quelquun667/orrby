<script lang="ts">
	import { tick } from 'svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import IncomingCard from './IncomingCard.svelte';
	import type { DevicesStore } from './store.svelte.ts';
	import type { Send } from './types';

	/*
	 * The notification of a file sent to this device: one card per file, at the
	 * top of the page, with what to do about it. Nothing on screen without one.
	 * "Later" (or Escape inside a card) puts it off: the file still waits in the
	 * Devices dialog, until it expires.
	 */
	let { store }: { store: DevicesStore } = $props();

	/** At most this many cards at once; the rest are one button away. */
	const SHOWN = 3;

	const shown = $derived(store.notified.slice(0, SHOWN));
	const more = $derived(store.notified.length - shown.length);
	let region = $state<HTMLElement | null>(null);

	/** Puts a card off, and leaves the focus where it can go on: the next card, or the page. */
	async function later(send: Send): Promise<void> {
		const hadFocus = region?.contains(document.activeElement) ?? false;
		store.dismiss(send);
		if (!hadFocus) return;
		await tick();
		const next = region?.querySelector<HTMLElement>('button, a[href]');
		if (next) next.focus();
		else (document.querySelector('[data-devices-button]') as HTMLElement | null)?.focus();
	}
</script>

{#if shown.length > 0}
	<div
		bind:this={region}
		role="region"
		aria-label={m.addon_devices_incoming_label()}
		aria-live="polite"
		class="pointer-events-none fixed inset-x-3 top-16 z-40 grid gap-2 md:start-auto md:end-4 md:top-auto md:bottom-4 md:w-96"
	>
		{#each shown as send (send.id)}
			<!-- Escape is a shortcut for "Later", which is a button of the card. -->
			<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
			<section
				role="group"
				aria-label={send.name}
				class="pointer-events-auto rounded-xl border bg-popover p-3.5 text-popover-foreground shadow-overlay"
				onkeydown={(event) => {
					if (event.key === 'Escape') {
						event.stopPropagation();
						void later(send);
					}
				}}
			>
				<IncomingCard {send} {store} onlater={() => void later(send)} />
			</section>
		{/each}
		{#if more > 0}
			<div class="pointer-events-auto justify-self-end">
				<Button
					type="button"
					size="sm"
					variant="secondary"
					onclick={() => (store.dialogOpen = true)}
				>
					{m.addon_devices_see_all({ count: store.notified.length })}
				</Button>
			</div>
		{/if}
	</div>
{/if}
