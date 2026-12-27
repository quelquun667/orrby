<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import ExternalLinkIcon from '@lucide/svelte/icons/external-link';
	import LoaderCircleIcon from '@lucide/svelte/icons/loader-circle';
	import { onDestroy, untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { copyText } from '#lib/clipboard.ts';
	import {
		backupUrl,
		binarySteps,
		docUrl,
		dockerSteps,
		podmanSteps,
		noticeOf,
		RECHECK_EVERY_MS,
		RECHECK_MAX_READS,
		textParts,
		type UpdateStep
	} from '#lib/admin/updates.ts';
	import { api, ApiError, type AdminUpdates } from '#lib/api/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import InstallChoice from '#lib/components/admin/InstallChoice.svelte';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import type { PendingGroup } from '#lib/forms/pending-group.svelte.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > About, "Updates": the daily check for a new version,
	 * its switch (saved with "Save", like the other settings), and when a
	 * newer release is out, the steps of the way Orrby is installed, each
	 * command with a copy button. A choice above them (Docker, Podman or binary only)
	 * starts on the installation detected.
	 * Orrby never updates itself (owner's decision, 2026-12-04).
	 */
	let {
		updates: initial,
		group,
		onexpired
	}: {
		updates: AdminUpdates;
		/** The About page shares one group between its sections, so the Save bar knows one source. */
		group?: PendingGroup;
		onexpired: () => void | Promise<void>;
	} = $props();

	let updates = $state.raw(untrack(() => initial));
	let draft = $state(untrack(() => initial.enabled));
	/** The reads after turning the switch back on ran out while it was still checking. */
	let slow = $state(false);
	let pollTimer: ReturnType<typeof setTimeout> | undefined;
	let gone = false;

	const locale = getLocale();
	const count = $derived(draft !== updates.enabled ? 1 : 0);

	$effect(() => {
		const source = {
			get count() {
				return count;
			},
			save,
			discard: () => {
				draft = updates.enabled;
			}
		};
		return group ? group.add(source) : pending.register(source);
	});

	// The banner and the menu dot follow what this page reads.
	$effect(() => {
		session.update = noticeOf(updates);
	});

	async function save() {
		let saved: boolean;
		try {
			const settings = await api.updateAdminSettings({ updateCheck: draft });
			saved = settings.updateCheck ?? draft;
			toast.success(m.updates_saved());
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await onexpired();
			else toast.error(m.updates_save_failed());
			return;
		}
		slow = false;
		if (!(await reread())) {
			// Saved, but not read again (network): the switch keeps the saved
			// value rather than going back to the one read before.
			const state = saved ? (updates.state === 'off' ? 'pending' : updates.state) : 'off';
			updates = { ...updates, enabled: saved, state };
		}
		draft = updates.enabled;
		if (updates.checking) poll(0);
	}

	/** Reads the state again; false when the read failed. */
	async function reread(): Promise<boolean> {
		try {
			const about = await api.adminAbout();
			if (about.updates) updates = about.updates;
			return true;
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await onexpired();
			return false;
		}
	}

	/** Reads again until the request is done, RECHECK_MAX_READS times at most. */
	function poll(reads: number) {
		clearTimeout(pollTimer);
		if (gone) return;
		if (reads >= RECHECK_MAX_READS) {
			slow = true;
			return;
		}
		pollTimer = setTimeout(async () => {
			await reread();
			if (updates.checking) poll(reads + 1);
		}, RECHECK_EVERY_MS);
	}

	// Opened while a request asked by the switch is running: wait for it too.
	if (untrack(() => initial.checking)) poll(0);

	onDestroy(() => {
		gone = true;
		clearTimeout(pollTimer);
		clearTimeout(copiedTimer);
	});

	let copied = $state<string | null>(null);
	let copiedTimer: ReturnType<typeof setTimeout> | undefined;
	async function copy(id: string, command: string) {
		if (await copyText(command)) {
			copied = id;
			toast.success(m.addons_tools_copied());
			clearTimeout(copiedTimer);
			copiedTimer = setTimeout(() => {
				copied = null;
			}, 2000);
		} else {
			toast.error(m.addons_tools_copy_failed());
		}
	}

	function when(iso: string | null): string {
		return iso ? formatExactDate(new Date(iso), locale) : '';
	}

	function reason(u: AdminUpdates): string {
		switch (u.error) {
			case 'network':
				return m.updates_error_network();
			case 'timeout':
				return m.updates_error_timeout();
			case 'redirect':
				return m.updates_error_redirect();
			case 'status':
				return m.updates_error_status({ status: String(u.errorStatus) });
			case 'too_large':
				return m.updates_error_too_large();
			default:
				return m.updates_error_invalid_response();
		}
	}

	const stateText = $derived.by(() => {
		switch (updates.state) {
			case 'off':
				return m.updates_state_off();
			case 'pending':
				return m.updates_state_pending();
			case 'available':
				return m.admin_update_banner({ latest: updates.latest, current: updates.current });
			case 'up_to_date':
				return m.updates_state_up_to_date({ current: updates.current });
			default:
				return m.updates_state_unreleased({
					latest: updates.latest,
					current: updates.current
				});
		}
	});

	type Install = AdminUpdates['install'];
	/** The steps shown: the installation detected at first, then the reader's choice. */
	let chosen = $state<Install>(untrack(() => initial.install));

	function stepsOf(kind: Install): UpdateStep[] {
		if (kind === 'docker') return dockerSteps(updates.latest);
		if (kind === 'podman') return podmanSteps(updates.latest);
		return binarySteps(updates.latest, updates.arch);
	}

	function stepText(id: string): string {
		switch (id) {
			case 'tag':
				return m.updates_step_tag();
			case 'pull':
				return m.updates_step_pull();
			case 'logs':
				return m.updates_step_logs();
			case 'download':
				return m.updates_step_download({ arch: updates.arch });
			case 'install':
				return m.updates_step_install();
			default:
				return m.updates_step_backup();
		}
	}
</script>

<!-- The links of this section go to GitHub (the release, the documentation at its tag). -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
{#snippet steps(kind: Install)}
	<ol id="updates-steps" class="flex flex-col gap-3" data-steps={kind}>
		{#each stepsOf(kind) as step, i (step.id)}
			<li class="flex flex-col gap-2">
				<p>
					<span class="font-semibold tabular-nums">{i + 1}.</span>
					{#each textParts(stepText(step.id)) as part, p (p)}{#if part.code}<code
								class="rounded bg-secondary px-1 py-0.5 font-mono text-[0.8125rem] break-words"
							>
								{part.text}
							</code>{:else}{part.text}{/if}{/each}
					{#if step.id === 'backup'}
						<a
							href={backupUrl(kind, updates.latest)}
							target="_blank"
							rel="noopener noreferrer"
							class="font-semibold text-primary-ink underline underline-offset-2 hover:no-underline"
						>
							{m.updates_backup_link()}
						</a>
					{/if}
				</p>
				{#if step.command}
					<div
						class="flex flex-wrap items-start gap-2"
						data-command={`${kind}-${step.id}`}
					>
						<!-- A phone shows each command whole (it wraps) with "Copy" under it; a
						     desktop keeps one line, scrolling sideways, with "Copy" beside it. -->
						<!-- A scrolling region must be reachable by keyboard to be scrolled. -->
						<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
						<pre
							tabindex="0"
							role="region"
							aria-label={m.updates_command_label({ n: String(i + 1) })}
							class="rounded min-w-0 basis-full overflow-x-auto bg-secondary px-3 py-2 font-mono text-[0.8125rem] leading-relaxed break-words whitespace-pre-wrap focus-visible:ring-[3px] focus-visible:ring-ring/40 focus-visible:outline-none sm:flex-1 sm:basis-0 sm:break-normal sm:whitespace-pre"><code
								>{step.command}</code
							></pre>
						<button
							type="button"
							class="inline-flex h-9 shrink-0 items-center gap-1.5 rounded-md bg-secondary px-3 text-sm font-semibold hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/40 focus-visible:outline-none"
							aria-label={m.updates_copy_label({ n: String(i + 1) })}
							onclick={() => copy(`${kind}-${step.id}`, step.command ?? '')}
						>
							{#if copied === `${kind}-${step.id}`}
								<CheckIcon class="size-4" aria-hidden="true" />
							{:else}
								<CopyIcon class="size-4" aria-hidden="true" />
							{/if}
							{m.addons_tools_copy()}
						</button>
					</div>
				{/if}
			</li>
		{/each}
	</ol>
{/snippet}

<section id="updates" class="mt-8 flex flex-col gap-4" aria-labelledby="updates-title">
	<h3 id="updates-title" class="text-lg font-semibold">{m.updates_title()}</h3>

	<div class="flex items-start gap-3 rounded-lg border border-border p-4">
		<Switch
			bind:checked={draft}
			disabled={pending.saving}
			aria-labelledby="updates-switch-label"
			aria-describedby="updates-switch-hint"
		/>
		<div class="min-w-0">
			<p id="updates-switch-label" class="font-semibold">{m.updates_switch()}</p>
			<p id="updates-switch-hint" class="text-sm text-muted-foreground">
				{m.updates_switch_hint()}
			</p>
		</div>
	</div>

	<div
		role="status"
		data-updates-state={updates.checking ? 'checking' : updates.state}
		class="flex flex-col gap-1.5 rounded-lg border border-border bg-card p-4"
	>
		{#if updates.checking && !slow}
			<p class="flex items-center gap-2 font-semibold">
				<LoaderCircleIcon
					class="size-4 animate-spin motion-reduce:animate-none"
					aria-hidden="true"
				/>
				{m.updates_state_checking()}
			</p>
		{:else}
			<p class="font-semibold">{stateText}</p>
			{#if slow}
				<p class="text-sm text-muted-foreground">{m.updates_check_slow()}</p>
			{/if}
		{/if}
		{#if updates.checkedAt}
			<p class="text-sm text-muted-foreground">
				{m.updates_checked_at({ date: when(updates.checkedAt) })}
			</p>
		{/if}
		{#if updates.error && updates.attemptAt}
			<p class="text-sm text-destructive" data-updates-error>
				{m.updates_error({ date: when(updates.attemptAt), reason: reason(updates) })}
			</p>
		{/if}
		{#if updates.releaseUrl}
			<a
				href={updates.releaseUrl}
				target="_blank"
				rel="noopener noreferrer"
				class="inline-flex w-fit items-center gap-1 text-sm font-semibold text-primary-ink underline underline-offset-2 hover:no-underline"
			>
				{m.updates_release_notes()}
				<ExternalLinkIcon class="size-3.5" aria-hidden="true" />
			</a>
		{/if}
	</div>

	{#if updates.state === 'available'}
		<div class="flex flex-col gap-4 rounded-lg border border-border p-4" data-update-how>
			<h4 class="font-semibold">{m.updates_how_title()}</h4>
			<InstallChoice
				bind:value={chosen}
				detected={updates.install}
				label={m.updates_install_choice()}
				controls="updates-steps"
			/>
			{@render steps(chosen)}
			<a
				href={docUrl(updates.latest, 'upgrade.md', 'upgrade')}
				target="_blank"
				rel="noopener noreferrer"
				class="inline-flex w-fit items-center gap-1 text-sm font-semibold text-primary-ink underline underline-offset-2 hover:no-underline"
			>
				{m.updates_full_guide()}
				<ExternalLinkIcon class="size-3.5" aria-hidden="true" />
			</a>
		</div>
	{/if}
</section>
<!-- eslint-enable svelte/no-navigation-without-resolve -->
