<script lang="ts">
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { percentOf, stepLabel } from '#lib/serverbackup/rules.ts';
	import type { BackupProgress } from '#lib/serverbackup/types.ts';

	/*
	 * The progress of a backup or of a restore: the step in words, a bar, and
	 * the objects and bytes done. The totals come from the estimate, so the
	 * bar only ever shows a share. The text sits in a live region that is
	 * there before the first number, and a screen reader hears the step.
	 */
	let { progress, title }: { progress: BackupProgress; title: string } = $props();

	const locale = getLocale();
	const percent = $derived(percentOf(progress.bytes_done, progress.bytes_total));
</script>

<div class="flex flex-col gap-2" data-backup-progress>
	<p class="font-semibold">{title}</p>
	<div role="status" class="text-sm text-muted-foreground">
		{stepLabel(progress.step)}
	</div>
	<Progress value={percent} aria-label={title} aria-valuetext={`${percent} %`} class="max-w-xl" />
	<p class="text-sm text-muted-foreground tabular-nums" data-backup-objects>
		{m.backup_progress_objects({ done: progress.objects_done, total: progress.objects_total })}
	</p>
	<p class="text-sm text-muted-foreground tabular-nums" data-backup-bytes>
		{m.backup_progress_bytes({
			done: formatBytes(progress.bytes_done, locale),
			total: formatBytes(progress.bytes_total, locale)
		})}
	</p>
</div>
