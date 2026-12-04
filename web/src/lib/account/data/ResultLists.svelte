<script lang="ts">
	import * as m from '#lib/paraglide/messages.js';
	import type { ImportSimplified, ImportSkipped } from './types.ts';
	import { lostLine, moreText, skipLine } from './text.ts';

	/*
	 * What an import left out (`skipped`) and what it kept without a detail
	 * (`simplified`), as two short lists, then how many more there are.
	 */
	let {
		skipped,
		simplified = [],
		more
	}: { skipped: ImportSkipped[]; simplified?: ImportSimplified[]; more: number } = $props();
</script>

{#if skipped.length > 0}
	<p class="mt-2 text-sm font-semibold">{m.my_data_report_skipped()}</p>
	<ul class="list-disc ps-5 text-sm text-muted-foreground" data-skipped>
		{#each skipped as item, index (index)}
			<li>{skipLine(item)}</li>
		{/each}
	</ul>
{/if}
{#if simplified.length > 0}
	<p class="mt-2 text-sm font-semibold">{m.my_data_report_simplified()}</p>
	<ul class="list-disc ps-5 text-sm text-muted-foreground" data-simplified>
		{#each simplified as item, index (index)}
			<li>{lostLine(item)}</li>
		{/each}
	</ul>
{/if}
{#if more > 0}
	<p class="mt-1 text-sm text-muted-foreground" data-more>{moreText(more)}</p>
{/if}
