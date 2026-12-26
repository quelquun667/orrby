<script lang="ts">
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import ChevronUpIcon from '@lucide/svelte/icons/chevron-up';
	import MinusIcon from '@lucide/svelte/icons/minus';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import type { PDFDocumentProxy, PDFDocumentLoadingTask, RenderTask } from 'pdfjs-dist';
	import { tick } from 'svelte';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import {
		viewer_loading,
		viewer_pdf_next,
		viewer_pdf_page,
		viewer_pdf_page_label,
		viewer_pdf_pages,
		viewer_pdf_previous,
		viewer_zoom_in,
		viewer_zoom_level,
		viewer_zoom_out
	} from '#lib/paraglide/messages.js';
	import {
		PDF_STEP,
		canvasScale,
		clampPage,
		clampPdfZoom,
		loadPdf,
		pdfDocumentParams
	} from '#lib/preview/pdf.ts';
	import { VIEWER_BUTTON } from '#lib/preview/ui.ts';
	import Fallback from './Fallback.svelte';

	/*
	 * A PDF as a column of pages, drawn on canvases with `pdfjs-dist` as they
	 * come near the screen (and only then: a long document costs what is seen).
	 * Text is not selectable and there is no search yet: the page is a picture.
	 */
	let { entry }: { entry: FileEntry } = $props();

	let status = $state<'loading' | 'ready' | 'failed'>('loading');
	let doc = $state.raw<PDFDocumentProxy | null>(null);
	let pageCount = $state(0);
	/** Height over width of the first page: the shape of the pages not drawn yet. */
	let ratio = $state(Math.SQRT2);
	let zoom = $state(1);
	let current = $state(1);
	let attempt = $state(0);
	let box = $state<HTMLDivElement | null>(null);
	let boxWidth = $state(0);

	/** Width of a page in CSS pixels: the window less its margins, at most 960, times the zoom. */
	const width = $derived(Math.min(Math.max(boxWidth - 32, 200), 960) * zoom);

	$effect(() => {
		void attempt;
		let cancelled = false;
		let task: PDFDocumentLoadingTask | null = null;
		status = 'loading';
		(async () => {
			try {
				const pdf = await loadPdf();
				task = pdf.getDocument(pdfDocumentParams(explorer.api.contentUrl(entry.id)));
				const loaded = await task.promise;
				if (cancelled) return void task.destroy();
				const first = await loaded.getPage(1);
				const view = first.getViewport({ scale: 1 });
				ratio = view.height / view.width;
				pageCount = loaded.numPages;
				doc = loaded;
				status = 'ready';
			} catch {
				if (!cancelled) status = 'failed';
			}
		})();
		return () => {
			cancelled = true;
			doc = null;
			void task?.destroy();
		};
	});

	/** Draws page `n` when it comes within 800 px of the window, again when the width changes. */
	function drawn(n: number) {
		return (node: HTMLElement) => {
			const loaded = doc;
			const cssWidth = width;
			if (!loaded) return;
			const canvas = node.querySelector('canvas');
			if (!canvas) return;
			let rendering: RenderTask | null = null;
			let started = false;
			let dead = false;
			async function draw() {
				if (started || !loaded || !canvas) return;
				started = true;
				try {
					const page = await loaded.getPage(n);
					if (dead) return;
					const density = Math.min(window.devicePixelRatio || 1, 2);
					const fit = cssWidth / page.getViewport({ scale: 1 }).width;
					const wanted = page.getViewport({ scale: fit * density });
					// A page of extreme proportions is drawn smaller, never refused.
					const shrink = canvasScale(Math.floor(wanted.width), Math.floor(wanted.height));
					const viewport =
						shrink < 1 ? page.getViewport({ scale: fit * density * shrink }) : wanted;
					canvas.width = Math.floor(viewport.width);
					canvas.height = Math.floor(viewport.height);
					node.style.height = `${wanted.height / density}px`;
					rendering = page.render({ canvas, viewport });
					await rendering.promise;
				} catch {
					// Cancelled by a zoom, or a page that does not draw: it stays blank.
				}
			}
			const watcher = new IntersectionObserver(
				(seen) => {
					if (seen.some((one) => one.isIntersecting)) void draw();
				},
				{ root: box, rootMargin: '800px 0px' }
			);
			watcher.observe(node);
			return () => {
				dead = true;
				watcher.disconnect();
				rendering?.cancel();
			};
		};
	}

	let frame = 0;
	function onscroll() {
		cancelAnimationFrame(frame);
		frame = requestAnimationFrame(() => {
			if (!box) return;
			const pages = box.querySelectorAll<HTMLElement>('[data-page]');
			const line = box.scrollTop + box.clientHeight / 3;
			let found = 1;
			for (const page of pages) {
				if (page.offsetTop <= line) found = Number(page.dataset.page);
				else break;
			}
			current = found;
		});
	}

	function goTo(page: number): void {
		const n = clampPage(page, pageCount, current);
		const node = box?.querySelector<HTMLElement>(`[data-page="${n}"]`);
		if (!box || !node) return;
		const calm = matchMedia('(prefers-reduced-motion: reduce)').matches;
		box.scrollTo({ top: node.offsetTop - 16, behavior: calm ? 'auto' : 'smooth' });
		current = n;
	}

	async function zoomBy(factor: number): Promise<void> {
		const page = current;
		zoom = clampPdfZoom(zoom * factor);
		await tick();
		const node = box?.querySelector<HTMLElement>(`[data-page="${page}"]`);
		if (box && node) box.scrollTop = node.offsetTop - 16;
	}

	function onkeydown(event: KeyboardEvent) {
		if (event.ctrlKey || event.metaKey || event.altKey) return;
		if (event.key === '+' || event.key === '=') void zoomBy(PDF_STEP);
		else if (event.key === '-') void zoomBy(1 / PDF_STEP);
		else return;
		event.preventDefault();
	}
</script>

{#if status === 'failed'}
	<Fallback {entry} failed onretry={() => attempt++} />
{:else}
	{#if status === 'loading'}
		<p role="status" class="grid size-full place-items-center text-sm text-white/80">
			{viewer_loading()}
		</p>
	{/if}
	<!-- A scroll area the keyboard can reach: arrows, Page Up/Down, Home/End. -->
	<!-- svelte-ignore a11y_no_noninteractive_tabindex, a11y_no_noninteractive_element_interactions -->
	<div
		bind:this={box}
		bind:clientWidth={boxWidth}
		{onscroll}
		{onkeydown}
		role="region"
		aria-label={viewer_pdf_pages({ name: entry.name })}
		tabindex="0"
		class={[
			'relative size-full overflow-auto overscroll-contain pb-24 outline-offset-[-2px]',
			{ hidden: status !== 'ready' }
		]}
	>
		<div class="flex min-w-max flex-col items-center gap-4 px-4 py-4">
			{#each { length: pageCount }, index (index)}
				<div
					data-page={index + 1}
					{@attach drawn(index + 1)}
					class="shrink-0 bg-white shadow-overlay"
					style:width="{width}px"
					style:height="{width * ratio}px"
				>
					<canvas
						class="block h-auto w-full"
						aria-label={viewer_pdf_page({ page: index + 1, count: pageCount })}
					></canvas>
				</div>
			{/each}
		</div>
	</div>

	{#if status === 'ready'}
		<div
			class="pointer-events-none absolute inset-x-0 bottom-4 z-10 flex justify-center max-md:bottom-3"
		>
			<div
				class="pointer-events-auto flex items-center gap-0.5 rounded-lg bg-black/70 p-1 text-white backdrop-blur-sm"
			>
				<button
					type="button"
					class={VIEWER_BUTTON}
					aria-label={viewer_pdf_previous()}
					title={viewer_pdf_previous()}
					disabled={current <= 1}
					onclick={() => goTo(current - 1)}
				>
					<ChevronUpIcon aria-hidden="true" />
				</button>
				<label class="flex items-center gap-1.5 px-1 text-sm tabular-nums">
					<span class="sr-only">{viewer_pdf_page_label()}</span>
					<input
						type="number"
						min="1"
						max={pageCount}
						value={current}
						class="h-8 w-12 rounded-md bg-white/15 text-center text-white outline-none focus-visible:ring-2 focus-visible:ring-white"
						onchange={(event) => goTo(event.currentTarget.valueAsNumber)}
					/>
					<span aria-hidden="true">/ {pageCount}</span>
				</label>
				<button
					type="button"
					class={VIEWER_BUTTON}
					aria-label={viewer_pdf_next()}
					title={viewer_pdf_next()}
					disabled={current >= pageCount}
					onclick={() => goTo(current + 1)}
				>
					<ChevronDownIcon aria-hidden="true" />
				</button>
				<span class="mx-1 h-5 w-px bg-white/25" aria-hidden="true"></span>
				<button
					type="button"
					class={VIEWER_BUTTON}
					aria-label={viewer_zoom_out()}
					title={viewer_zoom_out()}
					disabled={zoom <= 0.5}
					onclick={() => void zoomBy(1 / PDF_STEP)}
				>
					<MinusIcon aria-hidden="true" />
				</button>
				<span class="min-w-12 text-center text-sm tabular-nums" aria-live="polite">
					{viewer_zoom_level({ percent: Math.round(zoom * 100) })}
				</span>
				<button
					type="button"
					class={VIEWER_BUTTON}
					aria-label={viewer_zoom_in()}
					title={viewer_zoom_in()}
					disabled={zoom >= 4}
					onclick={() => void zoomBy(PDF_STEP)}
				>
					<PlusIcon aria-hidden="true" />
				</button>
			</div>
		</div>
	{/if}
{/if}
