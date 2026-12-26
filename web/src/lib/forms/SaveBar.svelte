<script lang="ts">
	import { Button } from '#lib/components/ui/button/index.ts';
	import { tick } from 'svelte';
	import * as m from '#lib/paraglide/messages.js';
	import { pending } from './pending.svelte.ts';

	/*
	 * The bar of a screen with pending changes: how many, "Cancel" and "Save".
	 * It sticks to the bottom of the scrolling area, shows only while something
	 * is pending, and is reached with Tab like any other part of the page.
	 * Nothing steals focus when it appears; a screen reader hears the count.
	 */
	let { onsave }: { onsave?: () => void } = $props();

	const count = $derived(pending.count);
	// A page that names its changes ("3 changes: Sync every (minutes)"): only names, never a value.
	const detail = $derived(pending.detail);

	/*
	 * `pending.nudge()` makes the bar draw the eye for a moment (a ring around
	 * it and two pulses; with reduced motion the ring stays still, nothing
	 * moves). It never moves the focus.
	 */
	const ATTENTION_MS = 1800;
	let attention = $state(false);
	let seen = pending.nudges;
	let timer: ReturnType<typeof setTimeout> | undefined;

	$effect(() => {
		const nudges = pending.nudges;
		if (nudges === seen) return;
		seen = nudges;
		attention = false;
		// Off, then on after the next update, so that a second nudge replays the pulse.
		void tick().then(() => {
			attention = true;
			clearTimeout(timer);
			timer = setTimeout(() => (attention = false), ATTENTION_MS);
		});
	});
	$effect(() => () => clearTimeout(timer));

	/*
	 * The toasts keep clear of the bar's buttons ("press Save" must not hide
	 * Save): the room from the bar's top to the bottom of the window, measured
	 * when it shows, when it changes size, when the window does, and at each
	 * nudge (the moment a "press Save" toast comes).
	 */
	let bar = $state<HTMLElement | undefined>();
	$effect(() => {
		void pending.nudges;
		const element = bar;
		if (count <= 0 || !element) {
			pending.barRoom = 0;
			return;
		}
		const measure = () => {
			pending.barRoom = Math.max(0, window.innerHeight - element.getBoundingClientRect().top);
		};
		measure();
		const observer = new ResizeObserver(measure);
		observer.observe(element);
		window.addEventListener('resize', measure);
		return () => {
			observer.disconnect();
			window.removeEventListener('resize', measure);
		};
	});
	$effect(() => () => (pending.barRoom = 0));
</script>

{#if count > 0}
	<div
		role="region"
		aria-label={m.pending_title()}
		data-slot="save-bar"
		data-attention={attention ? '' : undefined}
		bind:this={bar}
		class="sticky bottom-0 z-20 -mx-4 mt-6 -mb-4 flex flex-wrap items-center gap-x-4 gap-y-2 border-t border-border bg-popover px-4 py-3 shadow-overlay md:-mx-6 md:-mb-6 md:px-6"
	>
		<p class="flex-1 basis-48 font-semibold" role="status">
			{#if detail}
				<span data-save-bar-detail>{m.addon_form_savebar_detail({ count, detail })}</span>
			{:else}
				{m.pending_title()}
				<span class="font-normal text-muted-foreground">
					· {m.pending_count({ count })}
				</span>
			{/if}
		</p>
		<div class="flex flex-wrap gap-2">
			<Button variant="secondary" disabled={pending.saving} onclick={() => pending.discard()}>
				{m.action_cancel()}
			</Button>
			<Button
				data-save-button
				loading={pending.saving && !pending.askingPerson}
				onclick={() => {
					onsave?.();
					void pending.save();
				}}
			>
				{m.action_save()}
			</Button>
		</div>
	</div>
{/if}

<style>
	@keyframes save-bar-attention {
		0% {
			box-shadow: 0 0 0 0 color-mix(in oklab, var(--primary) 60%, transparent);
		}
		70% {
			box-shadow: 0 0 0 12px transparent;
		}
		100% {
			box-shadow: 0 0 0 0 transparent;
		}
	}

	[data-slot='save-bar'][data-attention] {
		outline: 2px solid var(--primary);
		outline-offset: -2px;
		animation: save-bar-attention 0.9s ease-out 2;
	}

	@media (prefers-reduced-motion: reduce) {
		[data-slot='save-bar'][data-attention] {
			animation: none;
		}
	}
</style>
