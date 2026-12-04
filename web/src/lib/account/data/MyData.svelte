<script lang="ts">
	import { activity } from '#lib/tasks/activity.svelte.ts';
	import { taskPercent } from '#lib/tasks/model.ts';
	import * as m from '#lib/paraglide/messages.js';
	import ExportBlock from './ExportBlock.svelte';
	import ImportArchive from './ImportArchive.svelte';
	import ImportFile from './ImportFile.svelte';
	import ImportReportView from './ImportReportView.svelte';
	import { latestImportTask, readReport } from './rules.ts';
	import { importTaskErrorText } from './text.ts';
	import { taskErrorText } from '#lib/tasks/error-text.ts';

	/*
	 * Account, "My data" (1.3, issues #8 and #22): the export of all one's data,
	 * with or without a passphrase, and the imports (an archive, or the file of
	 * one component), with their summary. The archive import is a task of the
	 * Activity panel: its summary is read from the task and shown here.
	 */
	const task = $derived(latestImportTask(activity.tasks));
	const report = $derived(task ? readReport(task.result) : null);
	const running = $derived(
		task !== null && (task.state === 'queued' || task.state === 'running')
	);
</script>

<section
	id="my-data"
	aria-labelledby="my-data-title"
	class="mt-6 rounded-xl border border-border-strong bg-card p-4 md:p-5"
>
	<h2 id="my-data-title" class="text-lg font-semibold">{m.my_data_title()}</h2>
	<p class="text-sm text-muted-foreground">{m.my_data_intro()}</p>

	<ExportBlock />

	<h3 class="mt-6 border-t border-border-strong pt-4 font-semibold">
		{m.my_data_import_title()}
	</h3>
	<ImportArchive />
	{#if running && task}
		<p role="status" class="mt-3 text-sm text-muted-foreground" data-import-running>
			{m.my_data_import_running({ percent: taskPercent(task) })}
		</p>
	{:else if task && report}
		<ImportReportView {report} name={task.input?.name} />
	{:else if task && task.state === 'failed'}
		<p role="alert" class="mt-3 text-sm text-destructive" data-import-failed>
			{importTaskErrorText(task.errorCode) || taskErrorText(task.errorCode)}
		</p>
	{/if}
	<ImportFile />
</section>
