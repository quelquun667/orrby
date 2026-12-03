<script lang="ts">
	import { onMount } from 'svelte';
	import { MediaQuery } from 'svelte/reactivity';
	import { Button } from '#lib/components/ui/button/index.ts';
	import type { LayoutDraft } from '#lib/home/customize.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { showAndFocus } from './actions.ts';
	import BlocksDrawer from './BlocksDrawer.svelte';
	import {
		BLOCK_TEXT,
		CUSTOMIZE_TITLE,
		DRAWER_ID,
		DRAWER_MIN_WIDTH,
		DRAWER_TITLE,
		HIDDEN_TOGGLE,
		controlId,
		focusFirst
	} from './blocks.ts';
	import TemplateSwitch from './TemplateSwitch.svelte';

	/*
	 * The top of the home page in Customize, on a wide screen: what the mode
	 * does, the template, the hidden blocks ("Available blocks") and "Done".
	 * Opening it puts the focus on its heading. "Available blocks" is a drawer
	 * over the page from 1100 px, else a panel under this header.
	 */
	let { draft, ondone }: { draft: LayoutDraft; ondone: () => void } = $props();

	let open = $state(false);
	const wide = new MediaQuery(`(min-width: ${DRAWER_MIN_WIDTH}px)`, false);
	const hidden = $derived(draft.layout.blocks.filter((b) => b.hidden).map((b) => b.id));

	/** Closes the drawer or the panel; the focus goes back to "Available blocks". */
	function close(): void {
		open = false;
		void focusFirst(HIDDEN_TOGGLE);
	}

	/**
	 * Escape closes the drawer first, from anywhere on the page (it is not
	 * modal), before it leaves Customize: the page only leaves on an Escape
	 * nobody took.
	 */
	function escape(e: KeyboardEvent): void {
		if (e.key !== 'Escape' || e.defaultPrevented || !open || !wide.current) return;
		e.preventDefault();
		close();
	}

	onMount(() => {
		document.getElementById(CUSTOMIZE_TITLE)?.focus();
	});
</script>

<svelte:window onkeydowncapture={escape} />

<div class="flex flex-wrap items-end gap-x-6 gap-y-3">
	<div class="min-w-0 flex-1 basis-80">
		<p class="text-sm text-muted-foreground">{m.home_customize_mode()}</p>
		<h1
			id={CUSTOMIZE_TITLE}
			tabindex="-1"
			class="text-[26px] font-bold tracking-tight outline-none"
		>
			{m.home_customize_title()}
		</h1>
		<p class="mt-1 max-w-[62ch] text-sm text-muted-foreground">{m.home_customize_body()}</p>
	</div>
	<div class="flex flex-wrap items-center gap-2">
		<TemplateSwitch {draft} />
		<Button
			id={HIDDEN_TOGGLE}
			variant="secondary"
			aria-expanded={open}
			aria-controls={open ? DRAWER_ID : undefined}
			onclick={() => (open = !open)}
		>
			{m.home_customize_hidden()}
			<span class="rounded-full bg-muted px-2 text-sm tabular-nums">{hidden.length}</span>
		</Button>
		<Button onclick={ondone}>{m.home_customize_done()}</Button>
	</div>
</div>

{#if open && wide.current}
	<BlocksDrawer {hidden} onclose={close} onadd={(id) => showAndFocus(draft, id)} />
{:else if open}
	<section
		id={DRAWER_ID}
		aria-labelledby={DRAWER_TITLE}
		class="mt-4 rounded-xl border bg-card p-4"
	>
		<h2 id={DRAWER_TITLE} class="text-base font-bold">{m.home_customize_hidden()}</h2>
		<p class="text-sm text-muted-foreground">{m.home_customize_hidden_body()}</p>
		{#if hidden.length === 0}
			<p class="mt-3 text-sm text-muted-foreground">{m.home_customize_hidden_none()}</p>
		{:else}
			<ul class="m-0 mt-3 grid list-none gap-2 p-0 md:grid-cols-2 xl:grid-cols-3">
				{#each hidden as id (id)}
					<li class="flex items-center gap-3 rounded-lg border px-3 py-2">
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
							onclick={() => showAndFocus(draft, id)}
						>
							{m.home_block_add()}
						</Button>
					</li>
				{/each}
			</ul>
		{/if}
	</section>
{/if}
