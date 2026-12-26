<script lang="ts">
	import { capturePointer, releasePointer } from '#lib/pointer-capture.ts';
	import ChevronLeftIcon from '@lucide/svelte/icons/chevron-left';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import HistoryIcon from '@lucide/svelte/icons/history';
	import XIcon from '@lucide/svelte/icons/x';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		history_back_to_present,
		history_bar_label,
		history_changes,
		history_close,
		history_day_label,
		history_next,
		history_now,
		history_prev,
		history_restore_folder,
		history_since,
		history_slider_label,
		history_value_at,
		history_viewing
	} from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';
	import {
		badgeDate,
		sharedMinutes,
		dayLabel,
		daysOf,
		fractionOf,
		instantAt,
		nearestPosition,
		stepDay,
		ticksOf,
		timeLabel
	} from './timeline.ts';
	import type { PastView } from './view.svelte.ts';

	/*
	 * The time bar: a slider whose stops are the instants where the folder
	 * changed (each position is a different state, nothing to ask between two),
	 * the oldest date it reaches, a badge that says which date the list shows,
	 * and the two ways out: back to the present, or restore the folder to that
	 * date. On a phone it is a sheet at the bottom with the days and the times
	 * as chips under the slider.
	 */
	let {
		view,
		phone = false,
		canRestore,
		onrestore,
		onclose
	}: {
		view: PastView;
		phone?: boolean;
		canRestore: boolean;
		onrestore: () => void;
		onclose: () => void;
	} = $props();

	const locale = $derived(getLocale());
	const count = $derived(view.stops.length);
	const isPast = $derived(view.position < count);
	const fraction = $derived(fractionOf(view.stops, view.nowS, view.position));
	const ticks = $derived(ticksOf(view.stops, view.changes, view.nowS));
	const days = $derived(daysOf(view.stops, view.changes));
	const currentDay = $derived(
		days.find((day) => view.position >= day.first && view.position <= day.last)
	);

	const changesAt = (position: number) =>
		view.changes
			.filter((change) => change.at === view.stops[position])
			.reduce((n, c) => n + c.n, 0);

	/** Stops that share a minute show their seconds, so no two read the same. */
	const sharing = $derived(sharedMinutes(view.stops));
	const stopDate = (at: number) => badgeDate(at, locale, view.nowS, sharing.has(at));

	/** What the slider says aloud: the date and how many items changed then, or "Now". */
	const valueText = $derived(
		isPast
			? history_value_at({
					date: stopDate(view.stops[view.position]),
					changes: history_changes({ count: changesAt(view.position) })
				})
			: history_now()
	);

	let track = $state<HTMLElement | null>(null);

	function positionAt(clientX: number): number {
		const rect = track!.getBoundingClientRect();
		const fraction = rect.width > 0 ? (clientX - rect.left) / rect.width : 1;
		return nearestPosition(view.stops, view.nowS, instantAt(view.stops, view.nowS, fraction));
	}

	let dragging = false;
	function ondown(event: PointerEvent) {
		if (event.button !== 0 || !track) return;
		dragging = true;
		capturePointer(track, event.pointerId);
		(event.currentTarget as HTMLElement).focus();
		void view.go(positionAt(event.clientX));
	}
	function onmove(event: PointerEvent) {
		if (dragging && track) void view.go(positionAt(event.clientX));
	}
	function onup(event: PointerEvent) {
		dragging = false;
		releasePointer(track, event.pointerId);
	}

	function onkey(event: KeyboardEvent) {
		let next: number | null = null;
		const { position } = view;
		switch (event.key) {
			case 'ArrowLeft':
			case 'ArrowDown':
				next = event.shiftKey
					? stepDay(view.stops, view.changes, position, -1)
					: position - 1;
				break;
			case 'ArrowRight':
			case 'ArrowUp':
				next = event.shiftKey
					? stepDay(view.stops, view.changes, position, 1)
					: position + 1;
				break;
			case 'PageDown':
				next = stepDay(view.stops, view.changes, position, -1);
				break;
			case 'PageUp':
				next = stepDay(view.stops, view.changes, position, 1);
				break;
			case 'Home':
				next = 0;
				break;
			case 'End':
				next = count;
				break;
			case 'Escape':
				event.preventDefault();
				onclose();
				return;
		}
		if (next === null) return;
		event.preventDefault();
		void view.go(next);
	}
</script>

<section
	aria-label={history_bar_label()}
	data-testid="time-bar"
	class={cn(
		'shrink-0 border-t bg-card',
		phone
			? 'fixed inset-x-0 bottom-0 z-30 flex flex-col gap-2.5 rounded-t-xl px-4 pt-3 pb-5 shadow-overlay'
			: 'flex flex-col gap-2 px-4 py-3 md:px-2.5'
	)}
>
	<div class="flex flex-wrap items-center gap-2">
		<span
			data-testid="time-badge"
			class={cn(
				'inline-flex h-8 items-center gap-1.5 rounded-full px-3 text-sm font-semibold',
				isPast ? 'bg-primary-soft text-primary-ink' : 'bg-secondary text-muted-foreground'
			)}
		>
			<HistoryIcon class="size-4" aria-hidden="true" />
			{isPast
				? history_viewing({ date: stopDate(view.stops[view.position]) })
				: history_now()}
		</span>
		<div class="flex-1"></div>
		<Button
			variant="ghost"
			size="icon"
			aria-label={history_prev()}
			disabled={view.position === 0}
			onclick={() => void view.go(view.position - 1)}
		>
			<ChevronLeftIcon aria-hidden="true" />
		</Button>
		<Button
			variant="ghost"
			size="icon"
			aria-label={history_next()}
			disabled={!isPast}
			onclick={() => void view.go(view.position + 1)}
		>
			<ChevronRightIcon aria-hidden="true" />
		</Button>
		{#if canRestore}
			<Button variant="secondary" disabled={!isPast} onclick={onrestore}>
				{history_restore_folder()}
			</Button>
		{/if}
		{#if isPast}
			<Button variant="secondary" onclick={() => void view.present()}>
				{history_back_to_present()}
			</Button>
		{/if}
		<Button variant="ghost" size="icon" aria-label={history_close()} onclick={onclose}>
			<XIcon aria-hidden="true" />
		</Button>
	</div>

	<div class="flex items-center gap-3">
		<span class="w-24 shrink-0 text-xs text-muted-foreground tabular-nums max-md:w-16">
			{history_since({ date: dayLabel(view.stops[0], locale) })}
		</span>
		<!-- A slider: the track takes the pointer, the thumb the keys. -->
		<div
			bind:this={track}
			class="relative h-10 min-w-0 flex-1 cursor-pointer touch-none select-none"
			onpointerdown={ondown}
			onpointermove={onmove}
			onpointerup={onup}
			onpointercancel={onup}
			role="presentation"
		>
			<div
				class="absolute inset-x-0 top-1/2 h-1.5 -translate-y-1/2 rounded-full bg-secondary"
			></div>
			{#each ticks as tick (tick.at)}
				<span
					aria-hidden="true"
					class="absolute top-1/2 h-3.5 w-0.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-border-strong"
					style:left="{tick.at * 100}%"
				></span>
			{/each}
			<div
				role="slider"
				tabindex="0"
				aria-label={history_slider_label()}
				aria-orientation="horizontal"
				aria-valuemin={0}
				aria-valuemax={count}
				aria-valuenow={view.position}
				aria-valuetext={valueText}
				data-testid="time-slider"
				class="absolute top-1/2 size-6 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-primary bg-card shadow-raised transition-[left] duration-(--duration-fast) ease-out outline-none focus-visible:ring-3 focus-visible:ring-ring/50 motion-reduce:transition-none"
				style:left="{fraction * 100}%"
				onkeydown={onkey}
			></div>
		</div>
		<span class="w-24 shrink-0 text-end text-xs text-muted-foreground max-md:w-16">
			{history_now()}
		</span>
	</div>

	{#if phone && days.length > 0}
		<div
			role="group"
			aria-label={history_day_label()}
			class="-mx-1 flex gap-1.5 overflow-x-auto px-1 pb-0.5"
		>
			{#each days as day (day.key)}
				<button
					type="button"
					aria-pressed={currentDay?.key === day.key}
					class="h-9 shrink-0 cursor-pointer rounded-full bg-secondary px-3 text-sm font-medium aria-pressed:bg-primary aria-pressed:text-primary-foreground"
					onclick={() => void view.go(day.last)}
				>
					{dayLabel(view.stops[day.first], locale)}
				</button>
			{/each}
		</div>
		{#if currentDay}
			<div class="-mx-1 flex gap-1.5 overflow-x-auto px-1 pb-0.5">
				{#each view.stops.slice(currentDay.first, currentDay.last + 1) as stop, offset (stop)}
					{const position = $derived(currentDay.first + offset)}
					<button
						type="button"
						aria-pressed={view.position === position}
						class="h-9 shrink-0 cursor-pointer rounded-md border px-2.5 text-sm tabular-nums aria-pressed:border-primary aria-pressed:bg-primary-soft aria-pressed:text-primary-ink"
						onclick={() => void view.go(position)}
					>
						{timeLabel(view.stops[position], locale, sharing.has(view.stops[position]))}
					</button>
				{/each}
			</div>
		{/if}
	{/if}
</section>
