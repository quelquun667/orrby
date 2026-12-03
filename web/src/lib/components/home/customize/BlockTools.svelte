<script lang="ts">
	import type { HomeBlockId } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import type { LayoutDraft } from '#lib/home/customize.svelte.ts';
	import { canMove } from '#lib/home/customize.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { hideAndFocus, moveAndFocus, moveKey } from './actions.ts';
	import { BLOCK_TEXT, controlId } from './blocks.ts';

	/*
	 * A block of the page in Customize, on a wide screen: "Move up", "Move
	 * down" and "Hide" on top, its name and what it shows in the middle. The
	 * block itself is dimmed and out of reach underneath.
	 */
	let { draft, id }: { draft: LayoutDraft; id: HomeBlockId } = $props();

	const name = $derived(BLOCK_TEXT[id].name());
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
	role="group"
	aria-label={name}
	class="absolute inset-0 z-10 flex flex-col items-center justify-center gap-1 px-3 pt-12 pb-3 text-center"
	onkeydown={(e) => moveKey(e, draft, id, 'shown')}
>
	<div
		class="absolute inset-x-1 top-1 flex items-center justify-end gap-1 rounded-lg bg-card p-1"
	>
		<Button
			id={controlId(id, 'up')}
			size="sm"
			variant="secondary"
			aria-label={m.home_block_up_label({ name })}
			disabled={!canMove(draft.layout, id, -1)}
			onclick={() => moveAndFocus(draft, id, -1, 'shown', controlId(id, 'up'))}
		>
			{m.home_block_up()}
		</Button>
		<Button
			id={controlId(id, 'down')}
			size="sm"
			variant="secondary"
			aria-label={m.home_block_down_label({ name })}
			disabled={!canMove(draft.layout, id, 1)}
			onclick={() => moveAndFocus(draft, id, 1, 'shown', controlId(id, 'down'))}
		>
			{m.home_block_down()}
		</Button>
		<Button
			id={controlId(id, 'hide')}
			size="sm"
			variant="secondary"
			aria-label={m.home_block_hide_label({ name })}
			onclick={() => hideAndFocus(draft, id)}
		>
			{m.home_block_hide()}
		</Button>
	</div>
	<div class="rounded-xl border bg-card px-4 py-2 shadow-overlay">
		<p class="m-0 font-bold">{name}</p>
		<p class="m-0 text-sm text-muted-foreground">{BLOCK_TEXT[id].desc()}</p>
	</div>
</div>
