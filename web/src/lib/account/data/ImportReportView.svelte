<script lang="ts">
	import * as m from '#lib/paraglide/messages.js';
	import ResultLists from './ResultLists.svelte';
	import type { ImportReport } from './types.ts';
	import { addonLine, addonName, filesLine, filesState } from './text.ts';

	/*
	 * The summary of an import of "All my data" (`result` of its task): a line
	 * for the files, one for each component, what was left out, and the flags
	 * (cancelled, interrupted by a stop of Orrby, or not known).
	 */
	let { report, name }: { report: ImportReport; name?: string } = $props();
</script>

<div
	class="mt-4 rounded-lg border border-border-strong bg-secondary/40 p-4"
	role="region"
	aria-labelledby="my-data-report-title"
	data-report
>
	<h3 id="my-data-report-title" class="font-semibold">
		{name ? m.my_data_report_for({ name }) : m.my_data_report_title()}
	</h3>
	{#if report.cancelled}<p class="mt-2 text-sm" data-cancelled>
			{m.my_data_report_cancelled()}
		</p>{/if}
	{#if report.interrupted}<p class="mt-2 text-sm" data-interrupted>
			{m.my_data_report_interrupted()}
		</p>{/if}
	{#if report.unknown}<p class="mt-2 text-sm" data-unknown>{m.my_data_report_unknown()}</p>{/if}

	<h4 class="mt-3 text-sm font-semibold">{m.my_data_report_files()}</h4>
	<p class="text-sm" data-files>{filesState(report.files)}</p>
	<p class="text-sm text-muted-foreground">{filesLine(report.files)}</p>
	<ResultLists skipped={report.files.skipped} more={report.files.more} />

	{#each report.addons as part (part.id)}
		<h4 class="mt-3 text-sm font-semibold">{addonName(part.id)}</h4>
		<p class="text-sm" data-addon={part.id} data-state={part.state}>{addonLine(part)}</p>
		{#if part.state === 'imported'}
			<ResultLists skipped={part.skipped} simplified={part.simplified} more={part.more} />
		{/if}
	{/each}
</div>
