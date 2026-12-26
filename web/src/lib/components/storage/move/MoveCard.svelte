<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { api, ApiError } from '#lib/api/index.ts';
	import type { AdminStorage, StorageMove, StorageMoveCheck } from '#lib/api/types.ts';
	import { fieldMessage } from '#lib/auth/messages.ts';
	import MoveConfirmDialog from '#lib/components/storage/move/MoveConfirmDialog.svelte';
	import MoveEstimate from '#lib/components/storage/move/MoveEstimate.svelte';
	import S3Fields, { type S3Key } from '#lib/components/storage/S3Fields.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		emptyS3,
		errorText,
		prefixMissing,
		startBody,
		targetOf,
		targetsFor,
		whereText
	} from '#lib/storage/move.ts';

	/*
	 * The card "Change storage": the target (local, S3, or another S3 when
	 * Orrby already uses S3), its fields, the test of the connection, then the
	 * estimate and the window that asks the last question. Nothing is sent
	 * before "Test the connection"; the keys typed stay in this form's memory
	 * and leave with the request. It is an action, not a setting: it does not
	 * go through the "Save" bar.
	 */
	let {
		storage,
		onstarted
	}: {
		storage: AdminStorage;
		onstarted: (move: StorageMove) => void;
	} = $props();

	const targets = $derived(targetsFor(storage.backend));
	let picked = $state<'local' | 's3' | null>(null);
	/** Encrypted files cannot go to the local disk: the server refuses it (files_encrypted). */
	const localLocked = $derived(storage.backend === 's3' && storage.encryption?.state === 'on');
	const kind = $derived<'local' | 's3'>(localLocked ? 's3' : (picked ?? targets[0].id));
	let values = $state(emptyS3());

	let checking = $state(false);
	let check = $state<StorageMoveCheck | null>(null);
	let fieldErrors = $state<Record<string, string>>({});
	let note = $state<string | null>(null);

	let confirmOpen = $state(false);
	let starting = $state(false);
	let startError = $state<string | null>(null);
	let startButton = $state<HTMLButtonElement | null>(null);

	/** Anything typed or chosen makes the last test out of date: the estimate goes. */
	function stale() {
		check = null;
		note = null;
	}

	function pick(id: 'local' | 's3') {
		picked = id;
		fieldErrors = {};
		stale();
	}

	function typed(key: S3Key | 'pathStyle') {
		delete fieldErrors[key];
		stale();
	}

	async function runCheck() {
		note = null;
		check = null;
		fieldErrors = {};
		if (kind === 's3' && prefixMissing(values.prefix)) {
			fieldErrors = { prefix: m.move_err_prefix() };
			return;
		}
		checking = true;
		try {
			check = await api.checkStorageMove(targetOf(kind, values));
		} catch (error) {
			if (error instanceof ApiError && error.code === 'validation' && error.fields) {
				const found: Record<string, string> = {};
				for (const [field, code] of Object.entries(error.fields)) {
					const short = field.replace(/^target\.s3\./, '');
					found[short] =
						short !== 'prefix'
							? fieldMessage(short, code)
							: code === 'required'
								? m.move_err_prefix()
								: m.move_err_prefix_invalid();
				}
				fieldErrors = found;
			} else note = errorText(error, storage);
		} finally {
			checking = false;
		}
	}

	async function start(ticked: boolean) {
		starting = true;
		startError = null;
		try {
			const answer = await api.startStorageMove(
				startBody(targetOf(kind, values), check, ticked)
			);
			confirmOpen = false;
			// The keys were sent: nothing of them stays in the form.
			values = emptyS3();
			check = null;
			onstarted(answer.move);
		} catch (error) {
			startError = errorText(error, storage);
		} finally {
			starting = false;
		}
	}

	const targetWhere = $derived(
		kind === 'local'
			? m.move_target_local()
			: whereText({ backend: 's3', s3: { ...values, pathStyle: values.pathStyle } })
	);
</script>

<section aria-labelledby="move-title" class="flex flex-col gap-3" data-testid="move-card">
	<div>
		<h3 id="move-title" class="text-lg font-semibold">{m.move_title()}</h3>
		<p class="text-sm text-muted-foreground">{m.move_intro()}</p>
	</div>
	<div class="flex flex-col gap-4 rounded-lg border border-border p-4">
		{#if targets.length > 1}
			<fieldset class="flex flex-col gap-2">
				<legend class="mb-1 font-semibold">{m.move_target_label()}</legend>
				{#each targets as target (target.id)}
					{const locked = $derived(localLocked && target.id === 'local')}
					<label class={['flex items-center gap-2', { 'text-muted-foreground': locked }]}>
						<input
							type="radio"
							name="move-target"
							class="size-4 accent-primary"
							value={target.id}
							checked={kind === target.id}
							disabled={locked}
							aria-describedby={locked ? 'move-local-locked' : undefined}
							onchange={() => pick(target.id)}
						/>
						{target.label}
					</label>
					{#if locked}
						<p id="move-local-locked" class="-mt-1 ml-6 text-sm text-muted-foreground">
							{m.move_target_local_locked()}
						</p>
					{/if}
				{/each}
			</fieldset>
		{/if}

		{#if kind === 's3'}
			<div class="grid gap-4 sm:grid-cols-2">
				<S3Fields
					bind:values
					idPrefix="move-s3"
					prefixLabel={m.move_prefix_label()}
					prefixHint={m.move_prefix_hint()}
					prefixPlaceholder="orrby/"
					errorFor={(key) => fieldErrors[key] ?? null}
					oninput={typed}
				/>
			</div>
		{/if}

		<div>
			<Button variant="secondary" disabled={checking} onclick={runCheck}>
				{m.move_check()}
			</Button>
		</div>

		{#if note}
			<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{note}</span>
			</p>
		{/if}

		{#if check}
			<MoveEstimate
				{check}
				current={storage}
				bind:startButton
				onstart={() => {
					startError = null;
					confirmOpen = true;
				}}
			/>
		{/if}
	</div>
</section>

<MoveConfirmDialog
	bind:open={confirmOpen}
	{check}
	target={targetWhere}
	busy={starting}
	error={startError}
	onconfirm={start}
/>
