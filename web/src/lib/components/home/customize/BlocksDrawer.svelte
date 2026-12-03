<script lang="ts">
	import LayoutDashboardIcon from '@lucide/svelte/icons/layout-dashboard';
	import XIcon from '@lucide/svelte/icons/x';
	import { onMount, tick } from 'svelte';
	import type { HomeBlockId } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { BLOCK_TEXT, DRAWER_ID, DRAWER_TITLE, HIDDEN_TOGGLE, controlId } from './blocks.ts';

	/*
	 * "Available blocks" on a wide screen (1100 px and more): a drawer of
	 * about 340 px on the right, over the page and not modal: the blocks stay
	 * in reach, Tab leaves it, Escape closes it. One card per hidden block
	 * with "Add". It slides in over 0.24 s, and does not move at all for a
	 * person who asks for less motion. A block added under the drawer is
	 * brought out from under it: the page makes room on its right.
	 */
	let {
		hidden,
		onclose,
		onadd
	}: {
		hidden: HomeBlockId[];
		onclose: () => void;
		onadd: (id: HomeBlockId) => void;
	} = $props();

	const WIDTH = 340;
	const GAP = 16;

	let top = $state(0);
	let right = $state(GAP);
	let drawer: HTMLElement | undefined = $state();

	/** The scrolling part of the home page, which the drawer covers. */
	function page(): HTMLElement | null {
		return (
			document.getElementById(HIDDEN_TOGGLE)?.closest<HTMLElement>('[data-home-page]') ?? null
		);
	}

	/** Under the toggle, on the right edge of the page, down to the bottom (or the save bar). */
	function place(): void {
		const host = page();
		if (!host) return;
		const bounds = host.getBoundingClientRect();
		const toggle = document.getElementById(HIDDEN_TOGGLE)?.getBoundingClientRect();
		top = Math.max(bounds.top + GAP / 2, (toggle?.bottom ?? 0) + GAP / 2);
		right = Math.max(GAP, window.innerWidth - (bounds.left + host.clientWidth) + GAP);
	}

	onMount(() => {
		place();
		document.getElementById(DRAWER_TITLE)?.focus();
		window.addEventListener('resize', place);
		return () => {
			window.removeEventListener('resize', place);
			const host = page();
			if (host) host.style.paddingRight = '';
		};
	});

	/** True when the block is, at least in part, under the drawer. */
	function covered(id: HomeBlockId): boolean {
		const block = document.querySelector<HTMLElement>(`[data-block="${id}"]`);
		if (!block || !drawer) return false;
		const a = block.getBoundingClientRect();
		const b = drawer.getBoundingClientRect();
		return a.right > b.left && a.left < b.right && a.bottom > b.top && a.top < b.bottom;
	}

	/**
	 * After "Add": a block that would stay hidden under the drawer makes the
	 * page leave room on its right (until the drawer closes), then scrolls
	 * to the block.
	 */
	async function reveal(id: HomeBlockId): Promise<void> {
		await tick();
		const host = page();
		if (host && covered(id)) {
			host.style.paddingRight = `${WIDTH + GAP * 2}px`;
			await tick();
		}
		document
			.querySelector<HTMLElement>(`[data-block="${id}"]`)
			?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
	}

	function add(id: HomeBlockId): void {
		onadd(id);
		void reveal(id);
	}
</script>

<aside
	id={DRAWER_ID}
	bind:this={drawer}
	aria-labelledby={DRAWER_TITLE}
	class="drawer fixed z-30 flex flex-col overflow-hidden rounded-xl border bg-card shadow-overlay"
	style:top="{top}px"
	style:right="{right}px"
	style:bottom="{Math.max(GAP, pending.barRoom + GAP / 2)}px"
	style:width="{WIDTH}px"
>
	<div class="flex items-start gap-2 border-b py-[18px] pr-3 pl-5">
		<div class="min-w-0 flex-1">
			<h2 id={DRAWER_TITLE} tabindex="-1" class="m-0 text-base font-bold outline-none">
				{m.home_customize_hidden()}
			</h2>
			<p class="m-0 mt-0.5 text-sm text-muted-foreground">
				{m.home_customize_hidden_body()}
			</p>
		</div>
		<Button
			variant="ghost"
			size="icon"
			class="-mt-1.5 size-8 pointer-coarse:size-11"
			aria-label={m.home_hidden_close()}
			onclick={onclose}
		>
			<XIcon aria-hidden="true" />
		</Button>
	</div>
	<div class="flex flex-col gap-2 overflow-y-auto px-4 py-3.5">
		{#if hidden.length === 0}
			<p class="m-0 px-1 py-3 text-muted-foreground">{m.home_customize_hidden_none()}</p>
		{:else}
			<ul class="m-0 flex list-none flex-col gap-2 p-0">
				{#each hidden as id (id)}
					<li class="flex items-center gap-3 rounded-[10px] border py-2.5 pr-2.5 pl-3">
						<span
							class="grid size-8 shrink-0 place-items-center rounded-md bg-primary/14 text-primary-ink"
						>
							<LayoutDashboardIcon class="size-4" aria-hidden="true" />
						</span>
						<span class="flex min-w-0 flex-1 flex-col">
							<span class="font-semibold">{BLOCK_TEXT[id].name()}</span>
							<span class="text-sm text-muted-foreground">
								{BLOCK_TEXT[id].desc()}
							</span>
						</span>
						<Button
							id={controlId(id, 'show')}
							size="sm"
							variant="secondary"
							aria-label={m.home_block_add_label({ name: BLOCK_TEXT[id].name() })}
							onclick={() => add(id)}
						>
							{m.home_block_add()}
						</Button>
					</li>
				{/each}
			</ul>
		{/if}
	</div>
</aside>

<style>
	@media (prefers-reduced-motion: no-preference) {
		.drawer {
			animation: drawer-in 0.24s cubic-bezier(0.2, 0.8, 0.2, 1) both;
		}
	}

	@keyframes drawer-in {
		from {
			transform: translateX(40px);
			opacity: 0;
		}
		to {
			transform: none;
			opacity: 1;
		}
	}
</style>
