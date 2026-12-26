<script lang="ts">
	import { capturePointer } from '#lib/pointer-capture.ts';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import RotateCwIcon from '@lucide/svelte/icons/rotate-cw';
	import MoveHorizontalIcon from '@lucide/svelte/icons/move-horizontal';
	import { MediaQuery } from 'svelte/reactivity';
	import {
		ROTATION_START,
		boxTransform,
		dragRotation,
		legendOrder,
		liftOf,
		stackLayers,
		stackOrder,
		type Rotation
	} from '#lib/home/model.ts';
	import { home_drag_hint, home_turn_left, home_turn_right } from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * A box of layers in CSS 3D (no 3D engine: only transform and opacity
	 * move). Each row of the legend is a layer; hovering, focusing or
	 * pressing a row or a layer lifts it, and the big figure follows. The
	 * box turns when dragged; with reduced motion it stays still and the
	 * other layers fade instead.
	 */
	export interface StackRow {
		id: string;
		label: string;
		bytes: number;
		color: string;
		/** The size as shown, and its share ("" for none). */
		size: string;
		percent: string;
	}

	let {
		title,
		hint,
		legendLabel,
		rows,
		capacity,
		free = null,
		note = null,
		tag,
		figure,
		more = null
	}: {
		title: string;
		hint: string;
		legendLabel: string;
		rows: StackRow[];
		/** Bytes the glass stands for; null: no glass. */
		capacity: number | null;
		/** The "Free" row under the layers (the glass lights up); null: none. */
		free?: { label: string; size: string } | null;
		/** A small line under the legend (the server's free space, when it is shown); null: none. */
		note?: string | null;
		tag: string;
		/** The big figure and its line, for the active row (null: none). */
		figure: (active: string | null) => { big: string; sub: string };
		/** A link to a page with the details of the box (the Storage page); null: none. */
		more?: { href: string; label: string } | null;
	} = $props();

	const FREE = 'free';
	const reduced = new MediaQuery('(prefers-reduced-motion: reduce)');

	let hovered = $state<string | null>(null);
	let selected = $state<string | null>(null);
	let rotation = $state<Rotation>(ROTATION_START);
	let dragging = $state(false);
	let drag: { x: number; y: number; from: Rotation; moved: boolean; id: string | null } | null =
		null;

	const active = $derived(hovered ?? selected);
	// The largest on top of the box and first in the legend (same order, top to bottom).
	const legend = $derived(legendOrder(rows));
	const stack = $derived(stackLayers(stackOrder(rows), capacity));
	const activeIndex = $derived(stack.layers.findIndex((layer) => layer.id === active));
	const shown = $derived(figure(active));
	const turn = $derived(reduced.current ? ROTATION_START : rotation);

	const SIDE = 160;
	const BASE = 10;

	function colorOf(id: string): string {
		return rows.find((row) => row.id === id)?.color ?? 'var(--muted-foreground)';
	}

	function pick(id: string) {
		selected = selected === id ? null : id;
	}

	function down(event: PointerEvent) {
		if (event.button !== 0) return;
		const target = (event.target as Element | null)?.closest('[data-layer]');
		drag = {
			x: event.clientX,
			y: event.clientY,
			from: rotation,
			moved: false,
			id: target?.getAttribute('data-layer') ?? null
		};
		capturePointer(event.currentTarget as Element, event.pointerId);
		dragging = true;
	}

	function move(event: PointerEvent) {
		if (!drag) return;
		const dx = event.clientX - drag.x;
		const dy = event.clientY - drag.y;
		if (Math.abs(dx) + Math.abs(dy) > 4) drag.moved = true;
		if (!drag.moved) return;
		hovered = null;
		rotation = dragRotation(drag.from, dx, dy, reduced.current);
	}

	/*
	 * Hovering a layer of the box lights it up. The scene listens for the whole
	 * box (it is decorative, aria-hidden: the rows on the side are the controls).
	 */
	function over(event: PointerEvent) {
		if (drag) return;
		const layer = (event.target as Element | null)?.closest('[data-layer]');
		hovered = layer?.getAttribute('data-layer') ?? null;
	}

	function leave() {
		if (!drag) hovered = null;
	}

	function up() {
		if (drag && !drag.moved && drag.id) pick(drag.id);
		drag = null;
		dragging = false;
	}

	function turnBy(degrees: number) {
		rotation = { ...rotation, turn: rotation.turn + degrees };
	}
</script>

<section aria-label={title} class="flex h-full flex-col gap-2 md:flex-row">
	<div class="flex w-full flex-col md:w-[276px] md:shrink-0">
		<div class="flex items-baseline justify-between gap-3">
			<h2 class="text-base font-bold">{title}</h2>
			{#if more}
				<!-- eslint-disable-next-line svelte/no-navigation-without-resolve -- the address comes from a resolving helper -->
				<a class="text-sm font-semibold text-primary-ink" href={more.href}>{more.label}</a>
			{/if}
		</div>
		<p class="text-sm text-muted-foreground">{hint}</p>
		<div class="mt-3.5 mb-2.5 min-h-[62px]" aria-live="polite">
			<p
				class="text-[34px] leading-tight font-bold tracking-tight tabular-nums max-md:text-[28px]"
			>
				{shown.big}
			</p>
			<p class="mt-1 text-sm text-muted-foreground">{shown.sub}</p>
		</div>
		<ul
			aria-label={legendLabel}
			class="m-0 flex list-none flex-col gap-0.5 p-0 max-md:order-last max-md:grid max-md:grid-cols-2 max-md:gap-2"
		>
			{#each legend as row (row.id)}
				<li>
					<button
						type="button"
						aria-pressed={selected === row.id}
						class={cn(
							'stack-row grid h-10 w-full cursor-pointer grid-cols-[14px_minmax(0,1fr)_auto_44px] items-center gap-2.5 rounded-md px-2.5 text-start transition-colors duration-(--duration-fast) max-md:h-12 max-md:grid-cols-[12px_minmax(0,1fr)_auto] max-md:gap-2 max-md:border max-md:px-2',
							active === row.id && 'bg-muted',
							active !== null && active !== row.id && 'text-muted-foreground'
						)}
						style:--c={row.color}
						onclick={() => pick(row.id)}
						onpointerenter={() => (hovered = row.id)}
						onpointerleave={() => (hovered = null)}
						onfocus={() => (hovered = row.id)}
						onblur={() => (hovered = null)}
					>
						<span class="size-3 rounded-[3px] bg-(--c)"></span>
						<span class="truncate font-semibold max-md:text-sm">{row.label}</span>
						<span class="text-sm text-muted-foreground tabular-nums">{row.size}</span>
						<span
							class="text-end text-sm text-muted-foreground tabular-nums max-md:hidden"
						>
							{row.percent}
						</span>
					</button>
				</li>
			{/each}
			{#if free}
				<li>
					<button
						type="button"
						aria-pressed={selected === FREE}
						class={cn(
							'grid h-10 w-full cursor-pointer grid-cols-[14px_minmax(0,1fr)_auto_44px] items-center gap-2.5 rounded-md px-2.5 text-start transition-colors duration-(--duration-fast) max-md:h-12 max-md:grid-cols-[12px_minmax(0,1fr)_auto] max-md:gap-2 max-md:border max-md:px-2',
							active === FREE && 'bg-muted',
							active !== null && active !== FREE && 'text-muted-foreground'
						)}
						onclick={() => pick(FREE)}
						onpointerenter={() => (hovered = FREE)}
						onpointerleave={() => (hovered = null)}
						onfocus={() => (hovered = FREE)}
						onblur={() => (hovered = null)}
					>
						<span
							class="box-border size-3 rounded-[3px] border-[1.5px] border-dashed border-muted-foreground"
						></span>
						<span class="truncate font-semibold max-md:text-sm">{free.label}</span>
						<span class="text-sm text-muted-foreground tabular-nums">{free.size}</span>
						<span class="max-md:hidden"></span>
					</button>
				</li>
			{/if}
		</ul>
		{#if note}
			<p class="mt-2 px-2.5 text-sm text-muted-foreground max-md:order-last">{note}</p>
		{/if}
	</div>

	<div class="relative min-w-0 flex-1">
		<div
			class={cn(
				'scene relative h-full min-h-[300px] touch-none select-none max-md:min-h-[360px]',
				reduced.current ? 'cursor-default' : dragging ? 'cursor-grabbing' : 'cursor-grab'
			)}
			onpointerdown={down}
			onpointermove={move}
			onpointerup={up}
			onpointercancel={up}
			onpointerover={over}
			onpointerleave={leave}
			aria-hidden="true"
		>
			<span
				class="absolute top-0 right-0 rounded-xl bg-muted px-2.5 py-1 text-sm font-semibold whitespace-nowrap text-muted-foreground"
			>
				{tag}
			</span>
			<div class={cn('tilt', dragging && 'dragging')} style:transform={boxTransform(turn)}>
				<div class="floor"></div>
				<div class="slab plate">
					<div class="f f-s" style:top="{SIDE}px" style:height="{BASE}px"></div>
					<div class="f f-n" style:top="-{BASE}px" style:height="{BASE}px"></div>
					<div class="f f-e" style:left="{SIDE}px" style:width="{BASE}px"></div>
					<div class="f f-w" style:left="-{BASE}px" style:width="{BASE}px"></div>
					<div class="f f-top" style:transform="translateZ({BASE}px)"></div>
				</div>
				{#each stack.layers as layer, i (layer.id)}
					{const h = $derived(layer.height)}
					{const c = $derived(colorOf(layer.id))}
					<div
						class={cn(
							'slab',
							active === layer.id && 'on',
							active !== null && active !== layer.id && reduced.current && 'faded'
						)}
						data-layer={layer.id}
						style:width="{SIDE}px"
						style:height="{SIDE}px"
						style:--c={c}
						style:transform="translateZ({BASE +
							layer.bottom +
							3 +
							liftOf(i, activeIndex, 16, reduced.current)}px)"
					>
						<div
							class="f f-s side-1"
							data-layer={layer.id}
							style:top="{SIDE}px"
							style:height="{h}px"
						></div>
						<div
							class="f f-n side-2"
							data-layer={layer.id}
							style:top="-{h}px"
							style:height="{h}px"
						></div>
						<div
							class="f f-e side-3"
							data-layer={layer.id}
							style:left="{SIDE}px"
							style:width="{h}px"
						></div>
						<div
							class="f f-w side-4"
							data-layer={layer.id}
							style:left="-{h}px"
							style:width="{h}px"
						></div>
						<div
							class="f f-top top"
							data-layer={layer.id}
							style:transform="translateZ({h}px)"
						></div>
					</div>
				{/each}
				{#if stack.glassHeight !== null}
					{const g = $derived(stack.glassHeight)}
					<div
						class={cn('slab glass', active === FREE && 'on')}
						style:transform="translateZ({BASE}px)"
					>
						<div class="f f-s" style:top="{SIDE}px" style:height="{g}px"></div>
						<div class="f f-n" style:top="-{g}px" style:height="{g}px"></div>
						<div class="f f-e" style:left="{SIDE}px" style:width="{g}px"></div>
						<div class="f f-w" style:left="-{g}px" style:width="{g}px"></div>
						<div class="f lid" style:transform="translateZ({g}px)"></div>
					</div>
				{/if}
			</div>
		</div>
		{#if !reduced.current}
			<div
				class="absolute right-0 bottom-0 flex items-center gap-1 text-sm text-muted-foreground"
			>
				<MoveHorizontalIcon class="size-4" aria-hidden="true" />
				<span class="me-2">{home_drag_hint()}</span>
				<button
					type="button"
					aria-label={home_turn_left()}
					class="grid size-9 cursor-pointer place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
					onclick={() => turnBy(-45)}
				>
					<RotateCcwIcon class="size-[18px]" aria-hidden="true" />
				</button>
				<button
					type="button"
					aria-label={home_turn_right()}
					class="grid size-9 cursor-pointer place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground"
					onclick={() => turnBy(45)}
				>
					<RotateCwIcon class="size-[18px]" aria-hidden="true" />
				</button>
			</div>
		{/if}
	</div>
</section>

<style>
	.scene {
		perspective: 1100px;
		perspective-origin: 50% 18%;
	}
	.tilt {
		position: absolute;
		left: 50%;
		top: 64%;
		width: 160px;
		height: 160px;
		margin: -80px 0 0 -80px;
		transform-style: preserve-3d;
		transition: transform 0.25s cubic-bezier(0.2, 0.8, 0.2, 1);
	}
	.tilt.dragging {
		transition: none;
	}
	.floor {
		position: absolute;
		inset: -46px;
		border-radius: 50%;
		background: radial-gradient(closest-side, var(--home-floor), transparent);
		transform: translateZ(-1px);
	}
	.slab {
		position: absolute;
		left: 0;
		top: 0;
		width: 160px;
		height: 160px;
		transform-style: preserve-3d;
		transition:
			transform 0.24s cubic-bezier(0.3, 1.35, 0.5, 1),
			opacity 0.2s ease-out;
	}
	.slab.faded {
		opacity: 0.35;
	}
	.f {
		position: absolute;
		left: 0;
		top: 0;
		width: 100%;
		height: 100%;
		box-sizing: border-box;
	}
	.f-s {
		transform-origin: top center;
		transform: rotateX(90deg);
	}
	.f-n {
		transform-origin: bottom center;
		transform: rotateX(-90deg);
	}
	.f-e {
		transform-origin: left center;
		transform: rotateY(-90deg);
	}
	.f-w {
		transform-origin: right center;
		transform: rotateY(90deg);
	}
	.top {
		background: color-mix(in srgb, var(--c) 88%, #fff);
		box-shadow: inset 0 0 0 1px rgb(255 255 255 / 0.18);
	}
	.slab.on .top {
		box-shadow: inset 0 0 0 2px rgb(255 255 255 / 0.7);
	}
	.side-1 {
		background: color-mix(in srgb, var(--c) 90%, #000);
	}
	.side-2 {
		background: color-mix(in srgb, var(--c) 78%, #000);
	}
	.side-3 {
		background: color-mix(in srgb, var(--c) 70%, #000);
	}
	.side-4 {
		background: color-mix(in srgb, var(--c) 62%, #000);
	}
	.plate .f {
		background: var(--home-plate-2);
	}
	.plate .f-top {
		background: var(--home-plate);
	}
	.plate .f-e,
	.plate .f-w {
		background: var(--home-plate-3);
	}
	.glass .f {
		backface-visibility: hidden;
		background: color-mix(in srgb, var(--primary) 5%, transparent);
		border-left: 1px solid var(--home-glass-line);
		border-right: 1px solid var(--home-glass-line);
		transition: background-color 0.2s ease-out;
		pointer-events: none;
	}
	.glass .lid {
		backface-visibility: visible;
		background: transparent;
		border: 1.5px dashed var(--home-glass-line);
		border-radius: 2px;
	}
	.glass.on .f {
		background: color-mix(in srgb, var(--primary) 16%, transparent);
		border-color: var(--primary);
	}
	.glass.on .lid {
		background: color-mix(in srgb, var(--primary) 10%, transparent);
	}
	@media (prefers-reduced-motion: reduce) {
		.tilt,
		.slab {
			transition: opacity 0.15s ease-out;
		}
	}
</style>
