<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import MinusIcon from '@lucide/svelte/icons/minus';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import RefreshIcon from '@lucide/svelte/icons/refresh-cw';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		action_download,
		action_retry,
		model_context_lost,
		model_loading,
		model_missing_parts,
		model_needs_files,
		model_no_webgl,
		model_reset,
		model_size,
		model_too_large,
		model_unreadable,
		model_unsupported,
		model_view_label,
		model_zoom_in,
		model_zoom_out,
		viewer_load_failed
	} from '#lib/paraglide/messages.js';
	import { fileAxesSize, sizeFigures } from '#lib/preview/model3d/frame.ts';
	import { modelKeyAction } from '#lib/preview/model3d/keys.ts';
	import {
		deviceViewLimits,
		meshLimitsFor,
		modelFormat,
		tooLargeToView
	} from '#lib/preview/model3d/limits.ts';
	import { loadModelViewer } from '#lib/preview/model3d/load.ts';
	import type { ModelEngine } from '#lib/preview/model3d/engine.ts';
	import { VIEWER_BUTTON } from '#lib/preview/ui.ts';

	/*
	 * A 3D model (STL, OBJ, 3MF, glTF) that turns, zooms and moves with the
	 * mouse, a finger or the keys. It takes links, not the API, so the
	 * explorer and the page of a shared link use the same view. three.js and
	 * the readers are fetched when the first model is opened (load.ts). Past
	 * the device's limits the download is offered and nothing is fetched.
	 */
	let {
		name,
		mime,
		size,
		contentUrl,
		relatedUrl,
		downloadUrl
	}: {
		name: string;
		mime: string;
		/** The size the list gives: a model too big for the device is not fetched. */
		size: number;
		contentUrl: string;
		/** The link of a file next to a .gltf; null where there is none to read. */
		relatedUrl: ((path: string) => string) | null;
		downloadUrl: string;
	} = $props();

	type Failure =
		| 'too_large'
		| 'corrupt'
		| 'unsupported'
		| 'no_webgl'
		| 'context_lost'
		| 'network'
		| 'needs_files';

	const MESSAGES: Record<Failure, () => string> = {
		too_large: model_too_large,
		corrupt: model_unreadable,
		unsupported: model_unsupported,
		no_webgl: model_no_webgl,
		context_lost: model_context_lost,
		network: viewer_load_failed,
		needs_files: model_needs_files
	};

	const sizeId = $props.id();
	let status = $state<'loading' | 'ready' | 'failed'>('loading');
	let failure = $state<Failure>('corrupt');
	let sizeLine = $state('');
	let missing = $state(false);
	let attempt = $state(0);
	let canvas = $state<HTMLCanvasElement | null>(null);
	let engine: ModelEngine | null = null;

	function fail(reason: Failure) {
		failure = reason;
		status = 'failed';
	}

	$effect(() => {
		void attempt;
		const target = canvas;
		if (!target) return;
		const controller = new AbortController();
		let current: ModelEngine | null = null;
		let observer: ResizeObserver | null = null;
		// Set when the browser took the context back: nothing later may show the view as ready.
		let lost = false;
		status = 'loading';
		missing = false;
		(async () => {
			const limits = deviceViewLimits();
			const format = modelFormat(name, mime) ?? 'stl';
			if (tooLargeToView(format, size, limits)) return fail('too_large');
			const meshLimits = meshLimitsFor(limits);
			let module: Awaited<ReturnType<typeof loadModelViewer>>;
			let bytes: ArrayBuffer;
			try {
				const [loaded, response] = await Promise.all([
					loadModelViewer(),
					fetch(contentUrl, { signal: controller.signal, credentials: 'same-origin' })
				]);
				if (!response.ok) return fail('network');
				module = loaded;
				bytes = await response.arrayBuffer();
			} catch {
				if (!controller.signal.aborted) fail('network');
				return;
			}
			if (controller.signal.aborted) return;
			if (bytes.byteLength > limits.maxBytes) return fail('too_large');
			try {
				current = module.createEngine(target, {
					onContextLost: () => {
						lost = true;
						fail('context_lost');
					}
				});
			} catch {
				return fail('no_webgl');
			}
			engine = current;
			const box = target.parentElement;
			if (box && typeof ResizeObserver === 'function') {
				observer = new ResizeObserver(() =>
					current?.resize(box.clientWidth, box.clientHeight)
				);
				observer.observe(box);
			}
			if (box) current.resize(box.clientWidth, box.clientHeight);
			try {
				const head = new Uint8Array(bytes);
				const kind = module.isGlb(head) ? 'glb' : format;
				let shown;
				if (kind === 'gltf' || kind === 'glb') {
					module.checkGltfBytes(head, meshLimits);
					shown = await current.showGltf(bytes, relatedUrl);
				} else {
					const answer = await module.readInWorker(
						{ format: kind, bytes, limits: meshLimits },
						controller.signal
					);
					if (lost) return;
					if ('error' in answer) return fail(answer.error);
					// The colours of an OBJ, from the .mtl next to it (#56): none when there is no file to read.
					let paint;
					if (kind === 'obj' && answer.materials?.length && relatedUrl) {
						const colours = await module.loadMtlColours(
							answer.mtllib ?? null,
							relatedUrl,
							controller.signal
						);
						if (controller.signal.aborted || lost) return;
						paint = module.paintOf(answer.materials, colours);
					}
					shown = current.showMesh(answer.positions, answer.indices, paint);
				}
				if (controller.signal.aborted || lost) return;
				sizeLine = model_size(
					sizeFigures(fileAxesSize(shown.box, kind), shown.triangles, getLocale())
				);
				missing = shown.missing > 0;
				status = 'ready';
			} catch (error) {
				if (controller.signal.aborted || lost) return;
				fail(
					error instanceof module.MeshError
						? error.code
						: error instanceof module.MissingParts
							? 'needs_files'
							: 'corrupt'
				);
			}
		})();
		return () => {
			controller.abort();
			observer?.disconnect();
			current?.dispose();
			if (engine === current) engine = null;
		};
	});

	function onkeydown(event: KeyboardEvent) {
		const action = modelKeyAction(event);
		if (!action || !engine) return;
		// Taken here: the viewer leaves a handled key alone, so the arrows do not change the file.
		event.preventDefault();
		if (action.kind === 'rotate') engine.rotate(action.left, action.up);
		else if (action.kind === 'pan') engine.pan(action.x, action.y);
		else if (action.kind === 'zoom') engine.zoom(action.factor);
		else engine.reset();
	}

	const retry = $derived(failure === 'network' || failure === 'context_lost');
</script>

<div class="absolute inset-0 flex flex-col p-3 md:px-16 md:py-4" data-testid="model-view">
	<div class="relative min-h-0 flex-1 overflow-hidden rounded-lg bg-muted">
		<!-- The contract of the view: a picture that takes the keys (role="img", tabindex="0"). -->
		<!-- svelte-ignore a11y_no_interactive_element_to_noninteractive_role -->
		<canvas
			bind:this={canvas}
			tabindex="0"
			role="img"
			aria-label={model_view_label({ name })}
			aria-describedby={sizeId}
			{onkeydown}
			class={[
				'block size-full touch-none outline-none focus-visible:ring-2 focus-visible:ring-primary focus-visible:ring-inset',
				status !== 'ready' && 'invisible'
			]}
		></canvas>

		{#if status === 'loading'}
			<p class="absolute inset-0 grid place-items-center text-muted-foreground" role="status">
				{model_loading()}
			</p>
		{:else if status === 'failed'}
			<div class="absolute inset-0 grid place-items-center overflow-auto p-4">
				<div
					class="flex w-full max-w-sm flex-col items-center gap-4 rounded-xl bg-card p-8 text-center text-card-foreground shadow-overlay"
					role="alert"
				>
					<FileIcon kind="model" class="rounded-2xl size-20" iconClass="size-9" />
					<h2 class="text-lg font-bold">{MESSAGES[failure]()}</h2>
					<div class="flex flex-wrap justify-center gap-2">
						{#if retry}
							<Button variant="secondary" onclick={() => attempt++}>
								<RefreshIcon aria-hidden="true" />
								{action_retry()}
							</Button>
						{/if}
						<Button href={downloadUrl} download>
							<DownloadIcon aria-hidden="true" />
							{action_download()}
						</Button>
					</div>
				</div>
			</div>
		{/if}

		{#if status === 'ready'}
			<div class="pointer-events-none absolute inset-x-2 bottom-2 flex flex-col gap-1.5">
				{#if missing}
					<p
						class="self-start rounded-md bg-card px-3 py-1.5 text-sm text-card-foreground shadow-raised"
						role="status"
					>
						{model_missing_parts()}
					</p>
				{/if}
				<div
					class="pointer-events-auto flex items-center gap-1 self-stretch rounded-lg bg-black/75 ps-3 pe-1 text-white"
				>
					<p id={sizeId} class="min-w-0 flex-1 py-1.5 text-xs leading-snug tabular-nums">
						{sizeLine}
					</p>
					<button
						type="button"
						class={VIEWER_BUTTON}
						aria-label={model_zoom_out()}
						title={model_zoom_out()}
						onclick={() => engine?.zoom(0.8)}
					>
						<MinusIcon aria-hidden="true" />
					</button>
					<button
						type="button"
						class={VIEWER_BUTTON}
						aria-label={model_zoom_in()}
						title={model_zoom_in()}
						onclick={() => engine?.zoom(1.25)}
					>
						<PlusIcon aria-hidden="true" />
					</button>
					<button
						type="button"
						class={VIEWER_BUTTON}
						aria-label={model_reset()}
						title={model_reset()}
						onclick={() => engine?.reset()}
					>
						<RotateCcwIcon aria-hidden="true" />
					</button>
				</div>
			</div>
		{:else}
			<p id={sizeId} class="sr-only">{sizeLine}</p>
		{/if}
	</div>
</div>
