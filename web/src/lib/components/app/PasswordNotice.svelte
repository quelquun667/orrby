<script lang="ts">
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import XIcon from '@lucide/svelte/icons/x';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { session } from '#lib/auth/session.svelte.ts';
	import { closePasswordNotice, passwordNoticeClosed } from '#lib/auth/password-notice.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * A thin band above the page when the server says the person's password no
	 * longer follows its rules (`passwordChangeAsked`): nothing is blocked, but
	 * it is told on every page, not only in Account (which has its own notice).
	 * It can be closed for the browsing session; changing the password ends it
	 * (AccountPassword clears the flag).
	 */
	let closed = $state(passwordNoticeClosed());
	const onAccount = $derived(page.route.id === '/(app)/account');
	const shown = $derived(session.user?.passwordChangeAsked === true && !closed && !onAccount);

	function close() {
		closePasswordNotice();
		closed = true;
	}
</script>

<div role="status" aria-live="polite">
	{#if shown}
		<div
			class="ui-enter flex items-start gap-x-3 gap-y-1 border-b bg-warning-soft px-4 py-1.5 text-sm font-medium max-md:py-2"
			data-password-notice
		>
			<TriangleAlertIcon class="mt-1 size-4 shrink-0 text-warning" aria-hidden="true" />
			<p class="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1">
				<span>{m.password_notice_text()}</span>
				<Button
					size="sm"
					variant="secondary"
					class="max-md:h-11"
					href={`${resolve('/(app)/account')}#account-password-title`}
				>
					{m.password_notice_change()}
				</Button>
			</p>
			<Button
				size="icon"
				variant="ghost"
				class="-my-1 shrink-0 max-md:size-11"
				aria-label={m.action_close()}
				onclick={close}
			>
				<XIcon aria-hidden="true" />
			</Button>
		</div>
	{/if}
</div>
