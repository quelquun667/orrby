<script lang="ts">
	import { capturePointer } from '#lib/pointer-capture.ts';
	import MaximizeIcon from '@lucide/svelte/icons/maximize';
	import MinusIcon from '@lucide/svelte/icons/minus';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import { isTyping } from '#lib/shell/keys.ts';
	import {
		viewer_image_hint,
		viewer_loading,
		viewer_zoom_fit,
		viewer_zoom_in,
		viewer_zoom_level,
		viewer_zoom_out
	} from '#lib/paraglide/messages.js';
	import { VIEWER_BUTTON } from '#lib/preview/ui.ts';
	import {
		FIT,
		STEP,
		clampPan,
		pinchFactor,
		swipeDirection,
		wheelFactor,
		zoomAt,
		type View
	} from '#lib/preview/zoom.ts';

	/*
	 * One picture, fitted to the window. The reduced copy (`thumb`) is shown
	 * first, then the original once it has loaded. Wheel and pinch zoom around
	 * the pointer, a drag moves a zoomed picture, a swipe at the fitted size
	 * goes to the neighbour. + - 0 zoom from the keyboard.
	 */
	let {
		src,
		thumb = null,
		alt,
		onswipe,
		onfail
	}: {
		src: string;
		thumb?: string | null;
		alt: string;
		onswipe: (side: 'previous' | 'next') => void;
		onfail: () => void;
	} = $props();

	let view = $state<View>(FIT);
	let frame = $state<HTMLDivElement | null>(null);
	let image = $state<HTMLImageElement | null>(null);
	/** The original has loaded: the reduced copy gives way to it. */
	let full = $state(false);
	let shown = $state(false);
	/** The reduced copy could not be loaded: the original shows at once. */
	let thumbFailed = $state(false);

	$effect(() => {
		// A new file: back to fitted, reduced copy again.
		const url = src;
		full = false;
		shown = false;
		thumbFailed = false;
		view = FIT;
		const probe = new Image();
		probe.onload = () => (full = true);
		probe.onerror = () => onfail();
		probe.src = url;
		return () => {
			probe.onload = null;
			probe.onerror = null;
		};
	});

	const current = $derived(full || thumbFailed ? src : thumb);

	function sizes(): { frame: DOMRect; content: { width: number; height: number } } | null {
		if (!frame || !image || !image.naturalWidth) return null;
		const box = frame.getBoundingClientRect();
		const fit = Math.min(box.width / image.naturalWidth, box.height / image.naturalHeight);
		return {
			frame: box,
			content: { width: image.naturalWidth * fit, height: image.naturalHeight * fit }
		};
	}

	function set(next: View): void {
		const s = sizes();
		view = s ? clampPan(next, s.frame, s.content) : next;
	}

	/** A client point, relative to the centre of the frame. */
	function local(x: number, y: number): { x: number; y: number } {
		const box = frame!.getBoundingClientRect();
		return { x: x - box.left - box.width / 2, y: y - box.top - box.height / 2 };
	}

	function zoomBy(factor: number, at = { x: 0, y: 0 }): void {
		set(zoomAt(view, factor, at));
	}

	/** The wheel zooms the picture, so it must not scroll the page: it needs a non-passive listener. */
	function wheel(node: HTMLElement) {
		const onwheel = (event: WheelEvent) => {
			event.preventDefault();
			zoomBy(wheelFactor(event.deltaY), local(event.clientX, event.clientY));
		};
		node.addEventListener('wheel', onwheel, { passive: false });
		return () => node.removeEventListener('wheel', onwheel);
	}

	// Not reactive on purpose: the pointers are read by the handlers only, never by the template.
	// eslint-disable-next-line svelte/prefer-svelte-reactivity
	const pointers = new Map<number, { x: number; y: number }>();
	let swipe: { x: number; y: number } | null = null;
	let moved = false;

	function onpointerdown(event: PointerEvent) {
		if (event.button !== 0) return;
		capturePointer(event.currentTarget as Element, event.pointerId);
		pointers.set(event.pointerId, { x: event.clientX, y: event.clientY });
		moved = false;
		swipe =
			pointers.size === 1 && view.scale === 1 ? { x: event.clientX, y: event.clientY } : null;
	}

	function onpointermove(event: PointerEvent) {
		const before = pointers.get(event.pointerId);
		if (!before) return;
		const after = { x: event.clientX, y: event.clientY };
		const others = [...pointers.entries()].filter(([id]) => id !== event.pointerId);
		if (others.length === 1) {
			// Two fingers: zoom around their middle, and follow it.
			const other = others[0][1];
			const factor = pinchFactor([before, other], [after, other]);
			const middle = local((after.x + other.x) / 2, (after.y + other.y) / 2);
			zoomBy(factor, middle);
			swipe = null;
		} else if (view.scale > 1) {
			set({ ...view, x: view.x + after.x - before.x, y: view.y + after.y - before.y });
		}
		if (Math.hypot(after.x - before.x, after.y - before.y) > 2) moved = true;
		pointers.set(event.pointerId, after);
	}

	function onpointerup(event: PointerEvent) {
		if (!pointers.delete(event.pointerId)) return;
		if (swipe && pointers.size === 0 && view.scale === 1) {
			const side = swipeDirection(event.clientX - swipe.x, event.clientY - swipe.y);
			if (side) onswipe(side);
		}
		swipe = null;
	}

	function ondblclick(event: MouseEvent) {
		if (moved && view.scale > 1) return;
		if (view.scale > 1) view = FIT;
		else zoomBy(2.5, local(event.clientX, event.clientY));
	}

	function onkeydown(event: KeyboardEvent) {
		if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey) return;
		if (isTyping(event.target)) return;
		if (event.key === '+' || event.key === '=') zoomBy(STEP);
		else if (event.key === '-') zoomBy(1 / STEP);
		else if (event.key === '0') view = FIT;
		else return;
		event.preventDefault();
	}

	const percent = $derived(Math.round(view.scale * 100));
</script>

<svelte:window {onkeydown} />

<div
	bind:this={frame}
	{@attach wheel}
	{onpointerdown}
	{onpointermove}
	{onpointerup}
	onpointercancel={onpointerup}
	{ondblclick}
	role="presentation"
	class={[
		'relative grid size-full touch-none place-items-center overflow-hidden select-none',
		{ 'cursor-grab': view.scale > 1 }
	]}
>
	{#if current}
		<img
			bind:this={image}
			src={current}
			{alt}
			draggable="false"
			onload={() => (shown = true)}
			onerror={() => (current === thumb ? (thumbFailed = true) : onfail())}
			class={[
				'max-h-full max-w-full object-contain will-change-transform motion-safe:transition-opacity motion-safe:duration-(--duration-base)',
				{ 'opacity-0': !shown }
			]}
			style:transform="translate({view.x}px, {view.y}px) scale({view.scale})"
		/>
	{/if}
	{#if !shown}
		<p role="status" class="absolute inset-0 grid place-items-center text-sm text-white/80">
			<span class="flex items-center gap-2">
				<span
					class="size-4 animate-spin rounded-full border-2 border-white/30 border-t-white motion-reduce:animate-none"
					aria-hidden="true"
				></span>
				{viewer_loading()}
			</span>
		</p>
	{/if}
</div>

<div
	class="pointer-events-none absolute inset-x-0 bottom-4 z-10 flex justify-center max-md:bottom-3"
>
	<div
		class="pointer-events-auto flex items-center gap-0.5 rounded-lg bg-black/70 p-1 text-white backdrop-blur-sm"
		role="group"
		aria-label={viewer_image_hint()}
	>
		<button
			type="button"
			class={VIEWER_BUTTON}
			aria-label={viewer_zoom_out()}
			title={viewer_zoom_out()}
			disabled={view.scale <= 1}
			onclick={() => zoomBy(1 / STEP)}
		>
			<MinusIcon aria-hidden="true" />
		</button>
		<span class="min-w-14 text-center text-sm tabular-nums" aria-live="polite">
			{viewer_zoom_level({ percent })}
		</span>
		<button
			type="button"
			class={VIEWER_BUTTON}
			aria-label={viewer_zoom_in()}
			title={viewer_zoom_in()}
			onclick={() => zoomBy(STEP)}
		>
			<PlusIcon aria-hidden="true" />
		</button>
		<button
			type="button"
			class={VIEWER_BUTTON}
			aria-label={viewer_zoom_fit()}
			title={viewer_zoom_fit()}
			disabled={view.scale === 1}
			onclick={() => (view = FIT)}
		>
			<MaximizeIcon aria-hidden="true" />
		</button>
	</div>
</div>
