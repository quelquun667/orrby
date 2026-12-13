<script lang="ts">
	import { resolve } from '$app/paths';
	import { api } from '#lib/api/index.ts';
	import type { OldStorage, StorageMove } from '#lib/api/types.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { moveBannerText } from '#lib/storage/move.ts';

	/*
	 * A thin band at the top of the pages, for administrators only: a storage
	 * move is running (with how much is copied) or the old storage has been
	 * kept for over 30 days. Read once when the page opens, then every minute;
	 * nobody else asks the server anything. A server that does not know the
	 * move (an older one) answers an error: the band simply stays away.
	 */
	const EVERY_MS = 60_000;
	const locale = getLocale();
	const admin = $derived(session.user?.isAdmin === true);

	let move = $state<StorageMove | null>(null);
	let old = $state<OldStorage | null>(null);

	async function read() {
		try {
			const answer = await api.storageMove();
			move = answer.move;
			old = answer.old;
		} catch {
			move = null;
			old = null;
		}
	}

	$effect(() => {
		if (!admin) {
			move = null;
			old = null;
			return;
		}
		void read();
		const timer = setInterval(() => {
			if (document.visibilityState !== 'hidden') void read();
		}, EVERY_MS);
		return () => clearInterval(timer);
	});

	const text = $derived(admin ? moveBannerText(move, old, locale) : null);
</script>

<div role="status" aria-live="polite">
	{#if text}
		<p
			data-slot="move-banner"
			class="ui-enter flex flex-wrap items-center justify-center gap-x-3 gap-y-1 border-b bg-warning-soft px-4 py-1.5 text-center text-sm font-medium"
		>
			<span>{text}</span>
			<a href={resolve('/(app)/admin/storage')} class="text-primary-ink underline">
				{m.move_banner_open()}
			</a>
		</p>
	{/if}
</div>
