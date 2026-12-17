<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { api } from '#lib/api/index.ts';
	import type { FilesEncryption } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		POLL_MS,
		controlsOf,
		isRunning,
		percentDone,
		progressText,
		reasonText
	} from '#lib/storage/crypt.ts';

	/*
	 * The pass in progress: a bar in bytes, the files and the data done, the
	 * time left when the server knows it, the state in words, a pause said
	 * plainly (the state comes from the database, so it is still there after a
	 * restart), and the buttons of this state. While the pass moves, the page
	 * reads the storage again every 2 seconds; a paused pass is not read: it
	 * does not move by itself. The list of the files it could not handle loads
	 * only when there are some to show.
	 */
	let {
		encryption,
		busy = false,
		onupdate,
		onpause,
		onresume,
		onretry,
		ondisable,
		onapprove,
		onagain
	}: {
		encryption: FilesEncryption;
		busy?: boolean;
		/** The storage read again while the pass runs. */
		onupdate: (encryption: FilesEncryption | null) => void;
		onpause: () => void | Promise<void>;
		onresume: () => void | Promise<void>;
		onretry: () => void | Promise<void>;
		/** Turn the encryption off from a pause for problems. */
		ondisable: () => void | Promise<void>;
		/** Receives the number of problems seen. */
		onapprove: (seen: number) => void | Promise<void>;
		/** Encrypt again, from a decryption in a pause for problems. */
		onagain: () => void | Promise<void>;
	} = $props();

	const locale = getLocale();
	const controls = $derived(controlsOf(encryption));
	const percent = $derived(percentDone(encryption));
	const why = $derived(encryption.paused ? reasonText(encryption) : '');
	const running = $derived(isRunning(encryption));
	const decrypting = $derived(encryption.state === 'decrypting');

	$effect(() => {
		if (!running) return;
		const timer = setInterval(() => {
			if (document.visibilityState === 'hidden') return;
			void api.adminStorage().then(
				(storage) => onupdate(storage.encryption ?? null),
				() => {
					// The next turn tries again; the page already says when the server is out of reach.
				}
			);
		}, POLL_MS);
		return () => clearInterval(timer);
	});
</script>

<section class="flex flex-col gap-3" data-testid="crypt-progress">
	<p class="font-semibold" role="status" data-testid="crypt-state">
		{decrypting ? m.crypt_state_decrypting() : m.crypt_state_encrypting()}
	</p>
	<div class="flex flex-col gap-3 rounded-lg border border-border p-4">
		<Progress value={percent} aria-label={m.crypt_progress_label()} />
		<p class="text-sm text-muted-foreground" data-testid="crypt-progress-text">
			{percent} % · {progressText(encryption, locale)}
		</p>
		{#if encryption.waitingForBackup}
			<p
				class="text-sm text-muted-foreground"
				role="status"
				data-testid="crypt-waiting-backup"
			>
				{m.crypt_waiting_backup()}
			</p>
		{/if}
		{#if encryption.versionsRemoved > 0}
			<p class="text-sm text-muted-foreground">
				{m.crypt_versions_removed({ count: encryption.versionsRemoved })}
			</p>
		{/if}
		{#if encryption.versionsKept > 0}
			<p class="text-sm text-muted-foreground" data-testid="crypt-versions-kept">
				{m.crypt_versions_kept({ count: encryption.versionsKept })}
			</p>
		{/if}
		{#if why && encryption.reason === 'admin'}
			<!-- A pause the administrator asked for is no problem: said plainly, not as an alert. -->
			<p class="text-sm text-muted-foreground" data-testid="crypt-paused-by-admin">{why}</p>
		{:else if why}
			<p
				role="alert"
				class="flex items-start gap-1.5 text-sm text-destructive"
				data-testid="crypt-pause-reason"
			>
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{why}</span>
			</p>
		{/if}
		{#if encryption.paused && encryption.reason === 'problems' && encryption.problems > 0}
			{#await import('#lib/components/storage/crypt/CryptProblems.svelte') then list}
				<list.default count={encryption.problems} />
			{/await}
		{/if}
		{#if controls.approve}
			<p class="text-sm" data-testid="crypt-approve-text">
				{m.crypt_approve_text({ count: encryption.problems })}
			</p>
		{/if}
		<div class="flex flex-wrap gap-2">
			{#if controls.pause}
				<Button
					variant="secondary"
					disabled={busy}
					onclick={() => onpause()}
					data-testid="crypt-pause"
				>
					{m.crypt_pause()}
				</Button>
			{/if}
			{#if controls.resume}
				<Button disabled={busy} onclick={() => onresume()} data-testid="crypt-resume">
					{m.crypt_resume()}
				</Button>
			{/if}
			{#if controls.retry}
				<Button disabled={busy} onclick={() => onretry()} data-testid="crypt-retry">
					{m.crypt_retry()}
				</Button>
			{/if}
			{#if controls.approve}
				<Button
					variant="destructive"
					disabled={busy}
					onclick={() => onapprove(encryption.problems)}
					data-testid="crypt-approve"
				>
					{m.crypt_approve()}
				</Button>
			{/if}
			{#if controls.disable}
				<Button
					variant="ghost"
					disabled={busy}
					onclick={() => ondisable()}
					data-testid="crypt-disable-stuck"
				>
					{m.crypt_disable()}
				</Button>
			{/if}
			{#if controls.again}
				<Button
					variant="ghost"
					disabled={busy}
					onclick={() => onagain()}
					data-testid="crypt-again"
				>
					{m.crypt_enable_again()}
				</Button>
			{/if}
		</div>
	</div>
</section>
