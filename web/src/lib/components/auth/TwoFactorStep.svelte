<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { ApiError, type User } from '#lib/api/index.ts';
	import { isOriginRefused, originRefusedMessage } from '#lib/api/origin-refused.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The code step of a sign-in with two-step sign-in: the password was right,
	 * and the server gave a token that lasts 5 minutes and takes 5 wrong codes.
	 * The field takes the app's 6 digits or a recovery code. An expired token
	 * (or the last wrong code) sends back to the password.
	 */
	let {
		token,
		onsignedin,
		onback
	}: {
		token: string;
		onsignedin: (user: User) => void | Promise<void>;
		/** Back to the password; `expired` says why. */
		onback: (expired: boolean) => void;
	} = $props();

	let code = $state('');
	let busy = $state(false);
	let problem = $state<'code' | 'rate' | 'unavailable' | 'network' | 'origin' | 'generic' | null>(
		null
	);
	let left = $state<number | null>(null);
	let input = $state<HTMLInputElement | null>(null);

	$effect(() => {
		input?.focus({ preventScroll: true });
	});

	const message = $derived.by(() => {
		switch (problem) {
			case 'code':
				return left === null ? m.twofa_error_code() : m.login_code_error({ count: left });
			case 'rate':
				return m.login_code_rate();
			case 'unavailable':
				return m.twofa_error_unavailable();
			case 'network':
				return m.err_network();
			case 'origin':
				return originRefusedMessage();
			case 'generic':
				return m.err_generic();
			default:
				return null;
		}
	});

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (busy) return;
		if (!code.trim()) {
			input?.focus();
			return;
		}
		busy = true;
		problem = null;
		try {
			const user = await session.loginCode({ token, code: code.trim() });
			await onsignedin(user);
		} catch (error) {
			code = '';
			input?.focus();
			if (!(error instanceof ApiError)) {
				problem = 'generic';
			} else if (error.code === 'challenge_expired') {
				onback(true);
			} else if (error.code === 'invalid_code') {
				left = error.attemptsLeft ?? null;
				if (left === 0) onback(true);
				else problem = 'code';
			} else if (error.code === 'rate_limited') {
				problem = 'rate';
			} else if (error.code === 'code_unavailable') {
				problem = 'unavailable';
			} else if (error.code === 'network') {
				problem = 'network';
			} else if (isOriginRefused(error)) {
				problem = 'origin';
			} else {
				problem = 'generic';
			}
		} finally {
			busy = false;
		}
	}
</script>

<h1 class="text-xl font-bold">{m.login_code_title()}</h1>
<p class="mt-1 text-muted-foreground">{m.login_code_intro()}</p>

<form novalidate class="mt-5 flex flex-col gap-4" onsubmit={submit}>
	{#if message}
		<p
			id="login-code-error"
			role="alert"
			class="flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-destructive"
		>
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			<span class="min-w-0 break-words">{message}</span>
		</p>
	{/if}
	<Field
		id="login-code"
		label={m.twofa_field_code_or_recovery()}
		bind:value={code}
		bind:ref={input}
		aria-describedby={message ? 'login-code-error' : undefined}
		autocomplete="one-time-code"
		autocapitalize="characters"
		spellcheck={false}
		inputClass="font-mono tracking-wider"
	/>
	<Button type="submit" loading={busy} class="w-full">{m.login_submit()}</Button>
	<Button type="button" variant="ghost" class="w-full" onclick={() => onback(false)}>
		{m.action_back()}
	</Button>
</form>
