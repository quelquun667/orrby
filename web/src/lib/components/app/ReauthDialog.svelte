<script lang="ts">
	import { tick } from 'svelte';
	import { api } from '#lib/api/index.ts';
	import { returnPath } from '#lib/auth/confirm.ts';
	import { confirmFailure } from '#lib/auth/confirm-texts.ts';
	import { confirmation } from '#lib/auth/confirm.svelte.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The window of the confirmed mode (#329; owner's decision, 2026-12-02): a
	 * sensitive action asks again who you are when the last sign-in or
	 * confirmation is older than 10 minutes. Mounted once in the app shell and
	 * opened by `confirmation.ask` (the client does it, for every screen).
	 *
	 * With a password: a password field, and a code field when two-step
	 * sign-in is on; the refused request is replayed by the client once the
	 * server says 204. Without one (an account of the single sign-on): the
	 * code first when it is asked, then the browser goes to the provider and
	 * comes back to this page with `?confirm=<value>` (read in the app
	 * layout). Focus starts on the first control, Tab stays inside, Enter
	 * confirms, Escape cancels, and focus returns to the button that was used.
	 */
	const how = $derived(confirmation.how);
	const open = $derived(how !== null);

	let password = $state('');
	let code = $state('');
	let problem = $state('');
	let busy = $state(false);
	let providerName = $state('');
	let passwordInput = $state<HTMLInputElement | null>(null);
	let codeInput = $state<HTMLInputElement | null>(null);
	let goButton = $state<HTMLButtonElement | null>(null);

	const method = $derived(how?.method ?? 'password');
	const needsCode = $derived(how?.needsCode === true);
	const name = $derived(providerName || m.confirm_sso_default_name());
	const ready = $derived(
		!busy &&
			(method === 'sso'
				? !needsCode || code.trim() !== ''
				: password !== '' && (!needsCode || code.trim() !== ''))
	);

	// A fresh window each time it opens: nothing typed stays once it closes.
	$effect(() => {
		if (!open) {
			password = code = problem = '';
			busy = false;
			return;
		}
		if (method === 'sso') {
			api.directory.ssoInfo().then(
				(info) => (providerName = info.label),
				() => {}
			);
		}
	});

	async function focusFirst() {
		await tick();
		if (method === 'password') passwordInput?.focus();
		else if (needsCode) codeInput?.focus();
		else goButton?.focus();
	}

	function onOpenAutoFocus(event: Event) {
		event.preventDefault();
		void focusFirst();
	}

	function onCloseAutoFocus(event: Event) {
		const opener = confirmation.opener;
		if (!opener?.isConnected) return;
		event.preventDefault();
		giveFocusBack(opener);
	}

	/**
	 * The button that was used is disabled while its request goes on (the
	 * replay is still running when the window closes): it takes the focus as
	 * soon as it is enabled again, for a second at the most, and never from
	 * a control the person has moved to meanwhile.
	 */
	function giveFocusBack(opener: HTMLElement, tries = 20) {
		opener.focus();
		const active = document.activeElement;
		const elsewhere =
			active !== null && active !== document.body && !active.closest('[data-reauth]');
		if (active === opener || elsewhere || tries <= 0 || !opener.isConnected) return;
		setTimeout(() => giveFocusBack(opener, tries - 1), 50);
	}

	function cancel() {
		if (!busy) confirmation.settle(false);
	}

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (!ready || !how) return;
		busy = true;
		problem = '';
		try {
			if (method === 'sso') {
				const { url } = await api.confirmSso({
					return: returnPath(new URL(location.href)),
					...(needsCode ? { code: code.trim() } : {})
				});
				// The person was told in this window that the page reloads: the
				// browser's own "leave this page?" warning would ask a second time.
				pending.leaving = true;
				setTimeout(() => {
					pending.leaving = false;
					busy = false;
				}, 5000);
				location.assign(url);
				return;
			}
			await api.confirm({ password, ...(needsCode ? { code: code.trim() } : {}) });
			confirmation.settle(true);
		} catch (error) {
			busy = false;
			const failure = confirmFailure(error);
			if (failure.kind === 'session') {
				// Too many wrong passwords closed the session, or it ended meanwhile.
				confirmation.settle(false);
				session.expire();
				return;
			}
			if (failure.kind === 'switch') {
				confirmation.switchTo(failure.method);
				await focusFirst();
				return;
			}
			problem = failure.text;
			if (failure.field === 'code') {
				code = '';
				codeInput?.focus();
			} else if (failure.field === 'password') {
				password = '';
				passwordInput?.focus();
			}
		}
	}
</script>

<Dialog.Root
	{open}
	onOpenChange={(next) => {
		if (!next) cancel();
	}}
>
	<Dialog.Content
		{onOpenAutoFocus}
		{onCloseAutoFocus}
		onEscapeKeydown={(event) => {
			if (busy) event.preventDefault();
		}}
		onInteractOutside={(event) => {
			if (busy) event.preventDefault();
		}}
		data-reauth
	>
		<Dialog.Header>
			<!-- pe-10: room for the close button, 44 px wide on a touch screen (12 px from the edge, 20 px of padding). -->
			<Dialog.Title class="pe-10 break-words">{m.confirm_title()}</Dialog.Title>
			<Dialog.Description>
				{method === 'sso' ? m.confirm_text_sso({ name }) : m.confirm_text_password()}
			</Dialog.Description>
		</Dialog.Header>
		<form class="grid gap-4" novalidate onsubmit={submit}>
			{#if method === 'password'}
				<Field
					id="reauth-password"
					label={m.confirm_password()}
					bind:value={password}
					bind:ref={passwordInput}
					password
					autocomplete="current-password"
				/>
			{/if}
			{#if needsCode}
				<Field
					id="reauth-code"
					label={m.confirm_code()}
					bind:value={code}
					bind:ref={codeInput}
					autocomplete="one-time-code"
				/>
			{/if}
			{#if method === 'sso'}
				<p class="text-sm font-medium" data-reauth-leave>{m.confirm_sso_leave()}</p>
			{/if}
			{#if problem}
				<p role="alert" class="text-sm text-destructive" data-reauth-error>{problem}</p>
			{/if}
			<Dialog.Footer>
				<Button type="button" variant="ghost" disabled={busy} onclick={cancel}>
					{m.confirm_cancel()}
				</Button>
				<Button type="submit" bind:ref={goButton} loading={busy} disabled={!ready && !busy}>
					{method === 'sso' ? m.confirm_sso_go({ name }) : m.confirm_go()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
