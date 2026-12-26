<script lang="ts">
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import { fade } from 'svelte/transition';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { sizeLabel } from '#lib/files/labels.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import { dayLabel } from './timeline.ts';
	import { VIRTUAL_MIN, visibleRange } from '#lib/files/virtual.ts';
	import {
		action_restore,
		col_modified,
		col_name,
		col_size,
		history_empty_at,
		history_list_label,
		history_restore_named,
		history_state_content,
		history_state_elsewhere,
		history_state_gone,
		history_state_gone_lost,
		history_state_moved,
		history_state_renamed,
		history_state_trashed
	} from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';
	import { fadeMs } from './motion.ts';
	import { badgeDate } from './timeline.ts';
	import { canRestoreRow, type PastRow } from './past-rows.ts';

	/*
	 * A folder as it was at a past date: read only. What was deleted since
	 * fades back in, what was renamed since shows its old name, what was added
	 * since fades out. A long folder draws only the rows near the screen.
	 */
	let {
		rows,
		at,
		canRestore,
		onrestore,
		onopen
	}: {
		rows: PastRow[];
		/** The instant shown, in seconds: what changed "since" is since this day. */
		at: number;
		canRestore: boolean;
		onrestore: (row: PastRow) => void;
		onopen: (row: PastRow) => void;
	} = $props();

	const ROW = 48;
	const nowS = Math.floor(Date.now() / 1000);
	const virtual = $derived(rows.length >= VIRTUAL_MIN);
	let scroller = $state<HTMLElement | null>(null);
	let top = $state(0);
	let height = $state(typeof window === 'undefined' ? 900 : window.innerHeight);
	const range = $derived(
		virtual
			? visibleRange({
					top,
					bottom: top + height,
					stride: ROW,
					columns: 1,
					count: rows.length,
					overscan: 1
				})
			: { start: 0, end: rows.length }
	);
	const drawn = $derived(
		rows.slice(range.start, range.end).map((row, i) => ({ row, index: range.start + i }))
	);
	// A moving list of many rows does not fade: scrolling would make it flicker.
	const ms = $derived(fadeMs(!virtual));

	const since = $derived(dayLabel(at, getLocale()));

	function stateText(row: PastRow): string | null {
		switch (row.now) {
			case 'content':
				return history_state_content({ date: since });
			case 'renamed':
				return history_state_renamed({ date: since, name: row.nowName ?? '' });
			case 'moved':
				return history_state_moved({ date: since });
			case 'trashed':
				return history_state_trashed({ date: since });
			case 'elsewhere':
				return history_state_elsewhere();
			case 'gone':
				return row.restorable ? history_state_gone() : history_state_gone_lost();
			default:
				return null;
		}
	}
</script>

{#if rows.length === 0}
	<p role="status" class="px-2.5 pt-10 text-center text-muted-foreground">{history_empty_at()}</p>
{:else}
	<div
		role="table"
		aria-label={history_list_label()}
		aria-rowcount={rows.length}
		class="hidden shrink-0 md:block"
	>
		<div
			role="row"
			class="grid h-8 grid-cols-[minmax(0,1fr)_100px_150px_40px] items-center gap-x-4 px-2.5 text-sm font-medium text-muted-foreground"
		>
			<div role="columnheader">{col_name()}</div>
			<div role="columnheader" class="justify-self-end">{col_size()}</div>
			<div role="columnheader">{col_modified()}</div>
			<div role="columnheader" class="sr-only">{action_restore()}</div>
		</div>
	</div>
	<div
		bind:this={scroller}
		bind:clientHeight={height}
		onscroll={() => (top = scroller?.scrollTop ?? 0)}
		class="min-h-0 flex-1 overflow-y-auto pb-6"
	>
		<ul
			aria-label={history_list_label()}
			class={cn(virtual ? 'relative' : 'flex flex-col gap-0.5')}
			style:height={virtual ? `${rows.length * ROW}px` : undefined}
		>
			{#each drawn as { row, index } (row.entry.id)}
				{const text = $derived(stateText(row))}
				{const greyed = $derived(row.now === 'gone' && !row.restorable)}
				<li
					in:fade={{ duration: ms }}
					out:fade={{ duration: ms }}
					data-testid="past-row"
					data-state={row.now}
					aria-posinset={virtual ? index + 1 : undefined}
					aria-setsize={virtual ? rows.length : undefined}
					class={cn(
						'group grid h-12 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 rounded-md px-2.5 hover:bg-accent md:grid-cols-[minmax(0,1fr)_100px_150px_40px]',
						virtual && 'absolute inset-x-0',
						greyed && 'opacity-60'
					)}
					style:top={virtual ? `${index * ROW}px` : undefined}
				>
					<div class="flex min-w-0 items-center gap-3">
						<FileIcon
							kind={row.entry.kind}
							class="size-8 rounded-md"
							iconClass="size-[18px]"
						/>
						<div class="flex min-w-0 flex-col">
							{#if row.entry.kind === 'folder' && !greyed}
								<button
									type="button"
									class="cursor-pointer truncate text-start font-medium hover:underline focus-visible:underline focus-visible:outline-none"
									onclick={() => onopen(row)}
								>
									{#key row.entry.name}<span in:fade={{ duration: ms }}>
											{row.entry.name}
										</span>{/key}
								</button>
							{:else}
								<span class="truncate font-medium" title={row.entry.name}>
									{#key row.entry.name}<span in:fade={{ duration: ms }}>
											{row.entry.name}
										</span>{/key}
								</span>
							{/if}
							{#if text}
								<span
									class="truncate text-xs text-muted-foreground"
									data-testid="past-state"
								>
									{text}
								</span>
							{/if}
						</div>
					</div>
					<span class="text-end text-sm text-muted-foreground tabular-nums max-md:hidden">
						{sizeLabel(row.entry)}
					</span>
					<span class="text-sm text-muted-foreground tabular-nums max-md:hidden">
						{row.entry.modifiedAt
							? badgeDate(
									Math.floor(row.entry.modifiedAt.getTime() / 1000),
									getLocale(),
									nowS
								)
							: '—'}
					</span>
					<span class="flex justify-end">
						{#if canRestore && canRestoreRow(row)}
							<Button
								variant="ghost"
								size="icon"
								class="opacity-0 group-focus-within:opacity-100 group-hover:opacity-100 max-md:opacity-100"
								aria-label={history_restore_named({ name: row.entry.name })}
								title={action_restore()}
								onclick={() => onrestore(row)}
							>
								<RotateCcwIcon aria-hidden="true" />
							</Button>
						{/if}
					</span>
				</li>
			{/each}
		</ul>
	</div>
{/if}
