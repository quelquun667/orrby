<script lang="ts">
	import { onDestroy, onMount, tick } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import {
		action_cancel,
		action_retry,
		convert_description,
		convert_format_label,
		convert_load_failed,
		convert_loading,
		convert_none,
		convert_none_many,
		convert_resize_forced,
		convert_resize_label,
		convert_size_hint,
		convert_size_label,
		convert_size_range,
		convert_start,
		convert_started,
		convert_title,
		convert_title_many,
		convert_too_many
	} from '#lib/paraglide/messages.js';
	import { activity } from '#lib/tasks/activity.svelte.ts';
	import { ConvertError, type ConvertApi, type ConvertOffer } from './client.ts';
	import { refusalText } from './errors.ts';
	import { MAX_FILES } from './menu.ts';
	import {
		commonOffers,
		formatName,
		parseSize,
		SIZE_DEFAULT,
		SIZE_MAX,
		SIZE_MIN
	} from './rules.ts';

	/*
	 * "Convert...": the formats the server offers for the file (for a
	 * selection, those every file can be given), the size of a picture when
	 * it is to be reduced, then one task per file. The result lands next to
	 * the original and shows in the Activity panel.
	 */
	let {
		entries,
		api,
		onclosed
	}: {
		entries: { id: string; name: string }[];
		api: ConvertApi;
		/** The dialog is closed: the caller may unmount it. */
		onclosed: () => void;
	} = $props();

	/** Offers are asked for this many files at a time. */
	const PARALLEL = 6;

	let open = $state(true);
	let phase = $state<'loading' | 'ready' | 'none' | 'failed'>('loading');
	let offers = $state.raw<ConvertOffer[]>([]);
	let chosen = $state('');
	let shrink = $state(false);
	let sizeText = $state(String(SIZE_DEFAULT));
	let busy = $state(false);
	let error = $state<string | null>(null);
	let sizeError = $state(false);
	let radios = $state<HTMLInputElement[]>([]);
	let turn = 0;

	const names = $derived(new Map(entries.map((entry) => [entry.id, entry.name])));
	const offer = $derived(offers.find((candidate) => candidate.id === chosen) ?? null);
	// A conversion that keeps the format has nothing to do without a size.
	const forced = $derived(offer?.needsSize === true);
	const sized = $derived(offer?.resize === true && (shrink || forced));
	const title = $derived(
		entries.length === 1
			? convert_title({ name: entries[0].name })
			: convert_title_many({ count: entries.length })
	);

	$effect(() => {
		if (!open) onclosed();
	});

	async function load(): Promise<void> {
		const mine = ++turn;
		phase = 'loading';
		if (entries.length > MAX_FILES) {
			phase = 'none';
			return;
		}
		try {
			const lists: ConvertOffer[][] = new Array<ConvertOffer[]>(entries.length);
			let next = 0;
			const worker = async (): Promise<void> => {
				while (next < entries.length) {
					const index = next++;
					lists[index] = await api.offers(entries[index].id);
				}
			};
			await Promise.all(Array.from({ length: Math.min(PARALLEL, entries.length) }, worker));
			if (mine !== turn) return;
			offers = commonOffers(lists);
			chosen = offers[0]?.id ?? '';
			phase = offers.length > 0 ? 'ready' : 'none';
		} catch {
			if (mine === turn) phase = 'failed';
			return;
		}
		// The focus was on "Cancel" while the choices came: it goes to the first one.
		await tick();
		const active = document.activeElement;
		if (mine === turn && active instanceof HTMLElement && active.hasAttribute('data-cancel')) {
			radios.find((radio) => radio?.checked)?.focus();
		}
	}

	onMount(() => void load());
	onDestroy(() => turn++);

	function pick(id: string): void {
		chosen = id;
		error = null;
	}

	async function onsubmit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (!offer || busy) return;
		let maxSide: number | undefined;
		if (sized) {
			const size = parseSize(sizeText);
			sizeError = size === null;
			if (size === null) return;
			maxSide = size;
		}
		busy = true;
		error = null;
		try {
			await api.convert({
				nodes: entries.map((entry) => entry.id),
				action: offer.id,
				...(maxSide === undefined ? {} : { maxSide })
			});
			toast.success(convert_started());
			// The panel looks at the server now and shows the task.
			activity.announce();
			open = false;
		} catch (failure) {
			error = refusalText(failure, names);
			// A refusal that says the file is gone or the options are wrong stays on screen.
			if (failure instanceof ConvertError && failure.code === 'bad_option') sizeError = true;
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<form class="grid gap-4" {onsubmit} data-slot="convert-dialog">
			<Dialog.Header>
				<Dialog.Title class="break-words">{title}</Dialog.Title>
				<Dialog.Description>{convert_description()}</Dialog.Description>
			</Dialog.Header>

			{#if entries.length > MAX_FILES}
				<p role="alert" class="text-sm text-destructive">
					{convert_too_many({ max: MAX_FILES })}
				</p>
			{:else if phase === 'loading'}
				<p role="status" class="text-sm text-muted-foreground">{convert_loading()}</p>
			{:else if phase === 'failed'}
				<div class="grid justify-items-start gap-2">
					<p role="alert" class="text-sm text-destructive">{convert_load_failed()}</p>
					<Button type="button" variant="secondary" onclick={() => void load()}>
						{action_retry()}
					</Button>
				</div>
			{:else if phase === 'none'}
				<p role="status" class="text-sm text-muted-foreground">
					{entries.length === 1 ? convert_none() : convert_none_many()}
				</p>
			{:else}
				<fieldset class="grid gap-2">
					<legend class="mb-1 text-sm font-semibold">{convert_format_label()}</legend>
					<div class="flex flex-wrap gap-2">
						{#each offers as candidate, index (candidate.id)}
							<label
								class="flex min-h-10 cursor-pointer items-center gap-2 rounded-md border px-3 text-sm font-semibold has-checked:border-primary has-checked:bg-primary-soft has-focus-visible:ring-[3px] has-focus-visible:ring-ring/40 pointer-coarse:min-h-11"
							>
								<input
									bind:this={radios[index]}
									type="radio"
									name="convert-format"
									value={candidate.id}
									checked={candidate.id === chosen}
									onchange={() => pick(candidate.id)}
									class="size-4 shrink-0 cursor-pointer accent-primary"
								/>
								{formatName(candidate.ext)}
							</label>
						{/each}
					</div>
				</fieldset>

				{#if offer?.resize}
					<div class="grid gap-2">
						<label class="flex cursor-pointer items-start gap-2.5 text-sm">
							<input
								type="checkbox"
								checked={shrink || forced}
								disabled={forced}
								onchange={(event) => (shrink = event.currentTarget.checked)}
								class="mt-0.5 size-4 shrink-0 cursor-pointer accent-primary"
							/>
							{convert_resize_label()}
						</label>
						{#if forced}
							<p class="text-sm text-muted-foreground">{convert_resize_forced()}</p>
						{/if}
						{#if sized}
							<div class="grid gap-1.5">
								<label for="convert-size" class="text-sm font-semibold">
									{convert_size_label()}
								</label>
								<Input
									id="convert-size"
									type="text"
									inputmode="numeric"
									autocomplete="off"
									class="max-w-40"
									bind:value={sizeText}
									aria-invalid={sizeError ? true : undefined}
									aria-describedby={sizeError
										? 'convert-size-error'
										: 'convert-size-hint'}
									oninput={() => (sizeError = false)}
								/>
								{#if sizeError}
									<p
										id="convert-size-error"
										role="alert"
										class="text-sm text-destructive"
									>
										{convert_size_range({ min: SIZE_MIN, max: SIZE_MAX })}
									</p>
								{:else}
									<p id="convert-size-hint" class="text-sm text-muted-foreground">
										{convert_size_hint()}
									</p>
								{/if}
							</div>
						{/if}
					</div>
				{/if}
			{/if}

			{#if error}
				<p role="alert" class="text-sm text-destructive">{error}</p>
			{/if}

			<Dialog.Footer>
				<!-- type=button: as the first button of the form, a default one would take Enter and cancel. -->
				<Dialog.Close
					type="button"
					data-cancel
					class={buttonVariants({ variant: 'ghost' })}
				>
					{action_cancel()}
				</Dialog.Close>
				<Button type="submit" disabled={phase !== 'ready' || busy}>
					{convert_start()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
