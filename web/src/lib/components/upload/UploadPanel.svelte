<script lang="ts">
	import AlertTriangleIcon from '@lucide/svelte/icons/triangle-alert';
	import CheckIcon from '@lucide/svelte/icons/check';
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import ChevronUpIcon from '@lucide/svelte/icons/chevron-up';
	import ClockIcon from '@lucide/svelte/icons/clock';
	import FolderOpenIcon from '@lucide/svelte/icons/folder-open';
	import ListXIcon from '@lucide/svelte/icons/list-x';
	import LoaderCircleIcon from '@lucide/svelte/icons/loader-circle';
	import PauseIcon from '@lucide/svelte/icons/pause';
	import PlayIcon from '@lucide/svelte/icons/play';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import UploadIcon from '@lucide/svelte/icons/upload';
	import XIcon from '@lucide/svelte/icons/x';
	import { onMount } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { goto } from '$app/navigation';
	import { ApiError } from '#lib/api/client.ts';
	import type { Task } from '#lib/api/types.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import { clearOfSaveBar, pending } from '#lib/forms/pending.svelte.ts';
	import { watchCopyTasks } from '#lib/files/copy-follow.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import { activity } from '#lib/tasks/activity.svelte.ts';
	import {
		quarter,
		resultName,
		taskActions,
		copyRootSpace,
		taskPercent,
		taskSummary
	} from '#lib/tasks/model.ts';
	import { importTaskErrorText } from '#lib/account/data/text.ts';
	import { taskErrorText } from '#lib/tasks/error-text.ts';
	import {
		COPY_KIND,
		copyTaskCancelled,
		copyTaskDone,
		copyTaskInterrupted,
		copyTaskKept,
		copyTaskShowName,
		copyTaskTitle
	} from '#lib/tasks/copy-text.ts';
	import { taskResultHref } from '#lib/tasks/show.ts';
	import { panelSummaryText } from '#lib/tasks/summary-text.ts';
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import * as Sheet from '#lib/components/ui/sheet/index.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		action_cancel,
		activity_action_failed,
		activity_clear_done,
		activity_list_label,
		activity_open,
		activity_show,
		activity_task_default,
		activity_task_done,
		activity_task_running,
		activity_title,
		my_data_task_done,
		my_data_task_name,
		activity_too_many,
		action_close,
		action_retry,
		upload_action_for,
		upload_action_restart,
		upload_cancel_all,
		upload_cancel_all_keep,
		upload_cancel_all_sent,
		upload_cancel_all_sent_none,
		upload_cancel_all_title,
		upload_clear,
		upload_collapse,
		upload_duration_hm,
		upload_duration_m,
		upload_duration_s,
		upload_error_expired,
		upload_error_file_type,
		upload_error_folder_gone,
		upload_error_forbidden,
		upload_error_key_locked,
		upload_error_name,
		upload_error_network,
		upload_error_quota,
		upload_error_disk_full,
		upload_error_session,
		upload_error_unknown,
		upload_error_too_large,
		upload_error_unsupported,
		upload_expand,
		upload_group_done,
		upload_group_more,
		upload_pause,
		upload_progress,
		upload_resume,
		upload_speed,
		upload_status_cancelled,
		upload_status_done,
		upload_status_paused,
		upload_status_queued,
		upload_status_finalizing,
		upload_status_retrying,
		upload_summary_failed,
		upload_time_left,
		upload_total_left
	} from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { uploads, type UploadTask } from '#lib/upload/index.ts';
	import { canRetry, type FailureKind } from '#lib/upload/failure.ts';
	import { panelRows } from '#lib/upload/panel-rows.ts';
	import { splitDuration } from '#lib/upload/speed.ts';
	import type { UploadSummary } from '#lib/upload/summary.ts';

	/*
	 * The Activity panel (the upload panel until #228): bottom right on a
	 * computer, a bar that opens a sheet on a phone. It shows the account's
	 * tasks (conversions...) and every file of the upload queue in one list,
	 * with their progress and the actions that fit their state, and warns
	 * before the page is closed while something is still being sent. It
	 * raises the toasts above itself.
	 */

	const PHONE_BOTTOM = 96;
	const DESKTOP_BOTTOM = 16;
	// Above the save bar of a screen with pending changes: Save stays in reach.
	const bottom = $derived(
		clearOfSaveBar(shell.isPhone ? PHONE_BOTTOM : DESKTOP_BOTTOM, pending.barRoom)
	);

	const locale = $derived(getLocale());
	const summary = $derived(uploads.summary);
	// A big drop is not one live row per file: the done ones are one line (see panel-rows.ts).
	const shown = $derived(panelRows(uploads.tasks));

	const taskList = $derived(activity.tasks);
	const taskSum = $derived(taskSummary(taskList));
	const visible = $derived(uploads.tasks.length > 0 || taskList.length > 0);
	const hasFinished = $derived(uploads.hasFinished || activity.hasFinished);
	// The uploads lead while they move, then the tasks.
	const uploading = $derived(summary.active - summary.paused > 0);
	// The time left for all the files, once measured (eta.ts): shown while they move.
	const totalLeft = $derived(
		uploading && uploads.timeLeft !== null
			? upload_total_left({
					time: durationText(uploads.timeLeft),
					count: durationCount(uploads.timeLeft)
				})
			: ''
	);
	const meterPercent = $derived(
		uploading || (uploads.tasks.length > 0 && taskSum.active === 0)
			? summary.percent
			: taskSum.percent
	);

	onMount(() => {
		activity.start();
		return () => activity.stop();
	});

	// A large copy that ended shows its items in the folder it went to (#98). The panel is the one
	// that follows the tasks, and stays mounted once the app has opened.
	$effect(() => watchCopyTasks(activity.tasks));

	let collapsed = $state(false);
	let sheetOpen = $state(false);

	// A conversion was just queued: a folded panel opens its list (a phone shows its bar).
	$effect(() => {
		if (activity.announced > 0) collapsed = false;
	});
	let height = $state(0);

	const errorText: Record<FailureKind, (input: { name: string }) => string> = {
		quota: upload_error_quota,
		disk_full: upload_error_disk_full,
		key_locked: upload_error_key_locked,
		file_type: upload_error_file_type,
		name: upload_error_name,
		folder_gone: upload_error_folder_gone,
		forbidden: upload_error_forbidden,
		session: upload_error_session,
		network: upload_error_network,
		unsupported: upload_error_unsupported,
		too_large: upload_error_too_large,
		expired: upload_error_expired,
		// A drop link is the visitor's, never the app's: the folder's words are the nearest.
		link_gone: upload_error_folder_gone,
		unknown: upload_error_unknown
	};

	function summaryText(value: UploadSummary, percent: number, announced = false): string {
		return panelSummaryText(value, percent, taskSum, announced);
	}

	function taskName(task: Task): string {
		if (task.kind === COPY_KIND) return copyTaskTitle(task, spaces.list);
		return (
			task.input?.name ??
			(task.kind === 'account.import' ? my_data_task_name() : activity_task_default())
		);
	}

	function taskStatus(task: Task): string {
		switch (task.state) {
			case 'queued':
				return upload_status_queued();
			case 'running':
				return activity_task_running({ percent: taskPercent(task) });
			case 'done':
				if (task.kind === 'account.import') return my_data_task_done();
				if (task.kind === COPY_KIND) return copyTaskDone(task) ?? upload_status_done();
				return task.output
					? activity_task_done({ name: task.output.name })
					: upload_status_done();
			case 'cancelled':
				if (task.kind === COPY_KIND)
					return copyTaskCancelled(task, upload_status_cancelled());
				return withKept(task, upload_status_cancelled());
			case 'failed':
				return (
					copyTaskInterrupted(task) ??
					withKept(
						task,
						importTaskErrorText(task.errorCode) || taskErrorText(task.errorCode)
					)
				);
		}
	}

	/** A copy cut keeps what it made: the status says how much, and where. */
	function withKept(task: Task, text: string): string {
		const kept = copyTaskKept(task);
		return kept ? `${text} · ${kept}` : text;
	}

	async function act(run: () => Promise<void>): Promise<void> {
		try {
			await run();
		} catch (error) {
			toast.error(
				error instanceof ApiError && error.code === 'too_many_tasks'
					? activity_too_many()
					: activity_action_failed()
			);
		}
	}

	/** "Show": the folder of the result, with the result selected. */
	function showResult(task: Task): void {
		const out = task.output;
		const href = taskResultHref(task, spaces.list);
		const spaceId = out ? out.spaceId : copyRootSpace(task);
		if (!href || spaceId === null) return;
		sheetOpen = false;
		// The folder may be kept from before the result was made: ask for it again.
		// A copy's output is the folder it went to (none for a space root); a
		// conversion's, a file in its folder.
		explorer.invalidate({
			spaceId,
			parentId: out ? (task.kind === COPY_KIND ? out.id : out.parentId) : null
		});
		// The address is resolved by taskResultHref (nav.ts), with the query added.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(href);
	}

	// Screen readers hear the summary every quarter, not every percent.
	const announcement = $derived(
		!visible
			? ''
			: summaryText(summary, quarter(summary.percent), true) +
					(summary.failed > 0 && summary.active > 0
						? `. ${upload_summary_failed({ count: summary.failed })}`
						: '')
	);

	function durationText(seconds: number): string {
		const { hours, minutes, seconds: rest } = splitDuration(seconds);
		if (hours > 0) return upload_duration_hm({ hours, minutes });
		if (minutes > 0) return upload_duration_m({ minutes });
		return upload_duration_s({ seconds: rest });
	}

	/**
	 * What the French "restante" agrees with: the number when one unit is said
	 * ("1 min", "1 s"), more than one when two are ("1 h 5 min").
	 */
	function durationCount(seconds: number): number {
		const { hours, minutes, seconds: rest } = splitDuration(seconds);
		if (hours > 0) return 2;
		return minutes > 0 ? minutes : rest;
	}

	/** The name the file has on the server once it arrived ("name (2).ext"), else the one sent. */
	const nameOf = (task: UploadTask) => task.finalName ?? task.name;

	function percentOf(task: UploadTask): number {
		return task.size === 0 ? 0 : Math.min(100, Math.floor((task.loaded / task.size) * 100));
	}

	function statusText(task: UploadTask): string {
		switch (task.status) {
			case 'queued':
				return upload_status_queued();
			case 'paused':
				return [
					upload_status_paused(),
					upload_progress({
						loaded: formatBytes(task.loaded, locale),
						total: formatBytes(task.size, locale)
					})
				].join(' · ');
			case 'done':
				return upload_status_done();
			case 'cancelled':
				return upload_status_cancelled();
			case 'failed':
				return errorText[task.failure?.kind ?? 'unknown']({ name: task.name });
			case 'running': {
				if (task.finalizing) return upload_status_finalizing();
				if (task.retrying) return upload_status_retrying();
				const parts = [
					upload_progress({
						loaded: formatBytes(task.loaded, locale),
						total: formatBytes(task.size, locale)
					})
				];
				if (task.speed > 0)
					parts.push(upload_speed({ speed: formatBytes(task.speed, locale) }));
				if (task.remaining !== null && task.speed > 0) {
					parts.push(
						upload_time_left({
							time: durationText(task.remaining),
							count: durationCount(task.remaining)
						})
					);
				}
				return parts.join(' · ');
			}
		}
	}

	// "Cancel all": shown while a file is queued, sending or paused, after a question.
	let cancelAllOpen = $state(false);
	const canCancelAll = $derived(summary.active > 0);
	$effect(() => {
		// Everything ended while the question was open: nothing left to cancel.
		if (!canCancelAll) cancelAllOpen = false;
	});

	function clearFinished(): void {
		uploads.clearFinished();
		activity.clearFinished();
	}

	function label(action: string, task: UploadTask): string {
		return upload_action_for({ action, name: nameOf(task) });
	}

	function onbeforeunload(event: BeforeUnloadEvent): void {
		if (!uploads.hasActive) return;
		// The browser shows its own text; this only asks it to ask.
		event.preventDefault();
		event.returnValue = '';
	}

	$effect(() => {
		if (!visible) {
			collapsed = false;
			sheetOpen = false;
		}
	});

	// Toasts sit above the panel instead of under it (the rule is in styles/shell.css).
	$effect(() => {
		const root = document.documentElement;
		if (!visible || height === 0) {
			root.style.removeProperty('--upload-clearance');
			return;
		}
		root.style.setProperty('--upload-clearance', `${bottom + height + 12}px`);
		return () => root.style.removeProperty('--upload-clearance');
	});
</script>

<svelte:window {onbeforeunload} />

<!-- Politely announced: a change of quarter, a file done or failed. -->
<div class="sr-only" role="status" aria-live="polite" aria-atomic="true">{announcement}</div>

{#snippet cancelAllButton()}
	<Button
		variant="ghost"
		size="sm"
		class="pointer-coarse:min-h-11"
		data-testid="cancel-all"
		onclick={() => (cancelAllOpen = true)}
	>
		{upload_cancel_all()}
	</Button>
{/snippet}

{#snippet iconButton(text: string, onclick: () => void, icon: typeof XIcon)}
	{const Icon = $derived(icon)}
	<Button
		variant="ghost"
		size="icon"
		class="size-8 pointer-coarse:size-11"
		aria-label={text}
		title={text}
		{onclick}
	>
		<Icon class="size-4" aria-hidden="true" />
	</Button>
{/snippet}

{#snippet row(task: UploadTask)}
	{const failed = $derived(task.status === 'failed')}
	{const open = $derived(
		task.status === 'queued' || task.status === 'running' || task.status === 'paused'
	)}
	<li class="flex items-start gap-3 px-4 py-3" data-status={task.status}>
		<span
			aria-hidden="true"
			class={[
				'mt-0.5 grid size-8 shrink-0 place-items-center rounded-md',
				failed && 'bg-destructive-soft text-destructive',
				task.status === 'done' && 'bg-success-soft text-success',
				open && 'bg-primary-soft text-primary-ink',
				task.status === 'cancelled' && 'bg-muted text-muted-foreground'
			]}
		>
			{#if failed}
				<AlertTriangleIcon class="size-4" />
			{:else if task.status === 'done'}
				<CheckIcon class="size-4" />
			{:else if task.status === 'paused'}
				<PauseIcon class="size-4" />
			{:else if task.status === 'queued'}
				<ClockIcon class="size-4" />
			{:else if task.status === 'cancelled'}
				<XIcon class="size-4" />
			{:else}
				<UploadIcon class="size-4" />
			{/if}
		</span>
		<div class="min-w-0 flex-1">
			<p class="truncate text-sm font-semibold" title={task.path}>{nameOf(task)}</p>
			<p class={['text-xs', failed ? 'text-destructive' : 'text-muted-foreground']}>
				{statusText(task)}
			</p>
			{#if open}
				<Progress value={percentOf(task)} aria-label={nameOf(task)} class="mt-2 h-1.5" />
			{/if}
		</div>
		<div class="-me-1 flex shrink-0 items-center">
			{#if task.status === 'running' || task.status === 'queued' || task.status === 'paused'}
				<!-- One button for both: it keeps the focus when Pause becomes Resume. -->
				{const paused = $derived(task.status === 'paused')}
				{@render iconButton(
					label(paused ? upload_resume() : upload_pause(), task),
					() => (paused ? uploads.resume(task.id) : uploads.pause(task.id)),
					paused ? PlayIcon : PauseIcon
				)}
			{:else if failed && canRetry(task.failure)}
				{@render iconButton(
					label(
						task.failure?.kind === 'expired' ? upload_action_restart() : action_retry(),
						task
					),
					() => uploads.retry(task.id),
					RotateCcwIcon
				)}
			{/if}
			{#if open}
				{@render iconButton(
					label(action_cancel(), task),
					() => uploads.cancel(task.id),
					XIcon
				)}
			{:else}
				{@render iconButton(
					label(upload_clear(), task),
					() => uploads.clear(task.id),
					XIcon
				)}
			{/if}
		</div>
	</li>
{/snippet}

{#snippet taskRow(task: Task)}
	{const actions = $derived(taskActions(task))}
	{const retryable = $derived(actions.retry && task.kind !== 'account.import')}
	{const failed = $derived(task.state === 'failed')}
	{const moving = $derived(task.state === 'queued' || task.state === 'running')}
	<li class="flex items-start gap-3 px-4 py-3" data-status={task.state} data-task={task.id}>
		<span
			aria-hidden="true"
			class={[
				'mt-0.5 grid size-8 shrink-0 place-items-center rounded-md',
				failed && 'bg-destructive-soft text-destructive',
				task.state === 'done' && 'bg-success-soft text-success',
				moving && 'bg-primary-soft text-primary-ink',
				task.state === 'cancelled' && 'bg-muted text-muted-foreground'
			]}
		>
			{#if failed}
				<AlertTriangleIcon class="size-4" />
			{:else if task.state === 'done'}
				<CheckIcon class="size-4" />
			{:else if task.state === 'queued'}
				<ClockIcon class="size-4" />
			{:else if task.state === 'cancelled'}
				<XIcon class="size-4" />
			{:else}
				<LoaderCircleIcon class="size-4 motion-safe:animate-spin" />
			{/if}
		</span>
		<div class="min-w-0 flex-1">
			<p class="truncate text-sm font-semibold" title={taskName(task)}>{taskName(task)}</p>
			<p class={['text-xs', failed ? 'text-destructive' : 'text-muted-foreground']}>
				{taskStatus(task)}
			</p>
			{#if moving}
				<Progress
					value={taskPercent(task)}
					aria-label={taskName(task)}
					class="mt-2 h-1.5"
				/>
			{/if}
		</div>
		<div class="-me-1 flex shrink-0 items-center">
			{#if actions.show}
				{@render iconButton(
					upload_action_for({
						action: activity_show(),
						name: copyTaskShowName(task) ?? resultName(task) ?? taskName(task)
					}),
					() => showResult(task),
					FolderOpenIcon
				)}
			{/if}
			{#if retryable}
				{@render iconButton(
					upload_action_for({ action: action_retry(), name: taskName(task) }),
					() => void act(() => activity.retry(task.id)),
					RotateCcwIcon
				)}
			{/if}
			{#if actions.cancel}
				{@render iconButton(
					upload_action_for({ action: action_cancel(), name: taskName(task) }),
					() => void act(() => activity.cancel(task.id)),
					XIcon
				)}
			{:else}
				{@render iconButton(
					upload_action_for({ action: upload_clear(), name: taskName(task) }),
					() => activity.clear(task.id),
					XIcon
				)}
			{/if}
		</div>
	</li>
{/snippet}

{#snippet note(text: string, status: string, done: boolean)}
	<li class="flex items-center gap-3 px-4 py-3" data-status={status}>
		<span
			aria-hidden="true"
			class={[
				'grid size-8 shrink-0 place-items-center rounded-md',
				done ? 'bg-success-soft text-success' : 'bg-muted text-muted-foreground'
			]}
		>
			{#if done}
				<CheckIcon class="size-4" />
			{:else}
				<ClockIcon class="size-4" />
			{/if}
		</span>
		<p class="min-w-0 flex-1 truncate text-sm font-semibold">{text}</p>
	</li>
{/snippet}

{#snippet list()}
	<ul aria-label={activity_list_label()} class="divide-y divide-border">
		{#each taskList as task (task.id)}
			{@render taskRow(task)}
		{/each}
		{#if shown.doneHidden > 0}
			{@render note(upload_group_done({ count: shown.doneHidden }), 'group-done', true)}
		{/if}
		{#each shown.rows as task (task.id)}
			{@render row(task)}
		{/each}
		{#if shown.moreHidden > 0}
			{@render note(
				upload_group_more({
					count: new Intl.NumberFormat(locale).format(shown.moreHidden)
				}),
				'group-more',
				false
			)}
		{/if}
	</ul>
{/snippet}

{#snippet meter()}
	<div aria-hidden="true" class="h-1 w-full overflow-hidden bg-muted">
		<div
			class="h-full w-full bg-primary transition-transform duration-(--duration-slow) ease-out motion-reduce:transition-none"
			style:transform={`translateX(-${100 - meterPercent}%)`}
		></div>
	</div>
{/snippet}

{#if visible}
	{#if shell.isPhone}
		<div
			bind:offsetHeight={height}
			class="fixed inset-x-3 z-30 overflow-hidden rounded-xl border bg-popover text-popover-foreground shadow-overlay"
			style:bottom={`${bottom}px`}
		>
			<button
				type="button"
				class="flex min-h-14 w-full cursor-pointer items-center gap-3 px-4 text-start"
				aria-label={`${activity_open()}: ${summaryText(summary, summary.percent)}`}
				onclick={() => (sheetOpen = true)}
			>
				<UploadIcon class="size-5 shrink-0 text-primary-ink" aria-hidden="true" />
				<span class="flex min-w-0 flex-1 flex-col">
					<span class="truncate text-sm font-semibold">
						{summaryText(summary, summary.percent)}
					</span>
					{#if totalLeft}
						<span class="truncate text-xs text-muted-foreground">{totalLeft}</span>
					{/if}
				</span>
				<ChevronUpIcon class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
			</button>
			{@render meter()}
		</div>
		<Sheet.Root bind:open={sheetOpen}>
			<Sheet.Content side="bottom" class="max-h-[80dvh]">
				<div class="flex items-center gap-2 border-b px-4 py-2">
					<Sheet.Title class="min-w-0 flex-1 truncate text-base font-semibold">
						{activity_title()}
					</Sheet.Title>
					{#if canCancelAll}
						{@render cancelAllButton()}
					{/if}
					{#if hasFinished}
						<Button variant="ghost" size="sm" onclick={clearFinished}>
							{activity_clear_done()}
						</Button>
					{/if}
					<Sheet.Close>
						{#snippet child({ props })}
							<Button
								{...props}
								variant="ghost"
								size="icon"
								aria-label={action_close()}
							>
								<XIcon class="size-4" aria-hidden="true" />
							</Button>
						{/snippet}
					</Sheet.Close>
				</div>
				<Sheet.Description class="sr-only">
					{summaryText(summary, summary.percent)}
				</Sheet.Description>
				<div class="overflow-y-auto pb-4">
					{@render list()}
				</div>
			</Sheet.Content>
		</Sheet.Root>
	{:else}
		<section
			bind:offsetHeight={height}
			aria-label={activity_title()}
			class="fixed z-40 w-[26rem] max-w-[calc(100vw-2rem)] overflow-hidden rounded-xl border bg-popover text-popover-foreground shadow-overlay"
			style:bottom={`${bottom}px`}
			style:right="16px"
		>
			<div class="flex items-center gap-1 ps-4 pe-2">
				<button
					type="button"
					class="flex min-h-12 min-w-0 flex-1 cursor-pointer items-center gap-2 text-start"
					aria-expanded={!collapsed}
					aria-controls="upload-panel-list"
					onclick={() => (collapsed = !collapsed)}
				>
					<span class="flex min-w-0 flex-1 flex-col py-1.5">
						<span class="truncate text-sm font-semibold">
							{summaryText(summary, summary.percent)}
						</span>
						{#if totalLeft}
							<span class="truncate text-xs text-muted-foreground">{totalLeft}</span>
						{/if}
					</span>
					<span class="sr-only">{collapsed ? upload_expand() : upload_collapse()}</span>
					{#if collapsed}
						<ChevronUpIcon
							class="size-4 shrink-0 text-muted-foreground"
							aria-hidden="true"
						/>
					{:else}
						<ChevronDownIcon
							class="size-4 shrink-0 text-muted-foreground"
							aria-hidden="true"
						/>
					{/if}
				</button>
				{#if canCancelAll}
					{@render cancelAllButton()}
				{/if}
				{#if hasFinished}
					{@render iconButton(activity_clear_done(), clearFinished, ListXIcon)}
				{/if}
			</div>
			{@render meter()}
			<div id="upload-panel-list" class="max-h-72 overflow-y-auto" hidden={collapsed}>
				{@render list()}
			</div>
		</section>
	{/if}
{/if}

<ConfirmDialog
	bind:open={cancelAllOpen}
	title={upload_cancel_all_title({ count: summary.active })}
	description={summary.done > 0
		? upload_cancel_all_sent({ count: summary.done })
		: upload_cancel_all_sent_none()}
	confirmLabel={upload_cancel_all()}
	cancelLabel={upload_cancel_all_keep()}
	onconfirm={() => {
		void uploads.cancelAll();
	}}
/>
