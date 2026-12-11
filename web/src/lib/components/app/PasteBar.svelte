<script lang="ts">
	import ClipboardPasteIcon from '@lucide/svelte/icons/clipboard-paste';
	import XIcon from '@lucide/svelte/icons/x';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { clipboard } from '#lib/files/clipboard.svelte.ts';
	import { pasteHere } from '#lib/files/copy.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import { pasteBarShown } from '#lib/files/empty-menu.ts';
	import {
		clip_bar_clear,
		clip_bar_label,
		clip_bar_many,
		clip_bar_one,
		clip_bar_paste
	} from '#lib/paraglide/messages.js';

	/*
	 * The "Paste" bar of a phone (#98): there is no right click, so what Orrby
	 * holds to paste waits at the bottom of the screen while a folder is open,
	 * to the left of the Add button. The selection bar takes the place of this
	 * one while rows are picked (SelectionBar.svelte).
	 */
	const shown = $derived(
		pasteBarShown({
			clipCount: clipboard.items.length,
			inCollection: explorer.collection !== null,
			canWrite: explorer.mayChange
		})
	);
	const label = $derived(
		clipboard.items.length === 1
			? clip_bar_one({ name: clipboard.items[0].name })
			: clip_bar_many({ count: clipboard.items.length })
	);

	function paste() {
		const target = explorer.target;
		if (!target) return;
		void pasteHere({ ...target, name: explorer.title });
	}
</script>

{#if shown}
	<div
		role="region"
		aria-label={clip_bar_label()}
		class="ui-enter fixed right-[5.5rem] bottom-5 left-4 z-30 flex min-h-14 items-center gap-1 rounded-xl border bg-card ps-3 pe-1 shadow-overlay md:hidden"
	>
		<span
			class="line-clamp-2 min-w-0 flex-1 text-sm leading-tight font-semibold break-words"
			role="status"
		>
			{label}
		</span>
		<Button variant="ghost" class="h-11 px-2.5" onclick={paste}>
			<ClipboardPasteIcon aria-hidden="true" />
			{clip_bar_paste()}
		</Button>
		<Button
			variant="ghost"
			size="icon"
			class="size-11"
			aria-label={clip_bar_clear()}
			onclick={() => clipboard.clear()}
		>
			<XIcon aria-hidden="true" />
		</Button>
	</div>
{/if}
