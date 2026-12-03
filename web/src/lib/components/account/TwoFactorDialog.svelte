<script lang="ts" module>
	export type TwoFactorMode = 'setup' | 'codes' | 'disable';
</script>

<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import { tick } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { api, ApiError } from '#lib/api/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import type { TwoFactorSetup } from '#lib/api/types.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The dialogs of two-step sign-in, one per action of the account page:
	 * `setup` (password, then the QR code and a first code, then the recovery
	 * codes), `codes` (password and a code, then 10 new codes) and `disable` (password
	 * and a code). Focus enters on the first field, moves to the field of
	 * each next step, Tab stays inside, Escape closes, and focus goes back to
	 * the button that opened it (except on the recovery codes, see `locked`).
	 * Secrets and codes live in this component
	 * only, and are dropped when it closes.
	 */
	let {
		open = $bindable(false),
		mode,
		ondone
	}: {
		open?: boolean;
		mode: TwoFactorMode;
		/** Called once the account changed (on, off, new codes). */
		ondone?: () => void;
	} = $props();

	let step = $state<'password' | 'scan' | 'codes'>('password');
	let password = $state('');
	let code = $state('');
	let setup = $state<TwoFactorSetup | null>(null);
	let codes = $state<string[]>([]);
	let busy = $state(false);
	let problem = $state<string | null>(null);
	let copied = $state(false);
	let passwordInput = $state<HTMLInputElement | null>(null);
	let codeInput = $state<HTMLInputElement | null>(null);
	let copyButton = $state<HTMLButtonElement | null>(null);

	// A fresh dialog each time it opens; nothing secret stays once it closes.
	$effect(() => {
		if (open) {
			step = 'password';
			problem = null;
			busy = false;
			copied = false;
		} else {
			password = '';
			code = '';
			setup = null;
			codes = [];
		}
	});

	const title = $derived(
		step === 'codes'
			? m.twofa_codes_title()
			: mode === 'setup'
				? m.twofa_setup_title()
				: mode === 'codes'
					? m.twofa_new_codes_title()
					: m.twofa_disable_title()
	);
	const intro = $derived(
		step === 'codes'
			? m.twofa_codes_intro()
			: step === 'scan'
				? m.twofa_scan_intro()
				: mode === 'codes'
					? m.twofa_new_codes_intro()
					: mode === 'disable'
						? m.twofa_disable_intro()
						: m.twofa_password_intro()
	);
	const ready = $derived(
		!busy &&
			(step === 'scan'
				? code.trim() !== ''
				: password !== '' && (mode === 'setup' || code.trim() !== ''))
	);
	/**
	 * Closing is refused while a call is in flight, and on the recovery codes:
	 * they are shown once, so only "I kept them" closes there (not Escape, a
	 * click outside or the X).
	 */
	const locked = $derived(busy || step === 'codes');
	/** The key in groups of 4, easier to type into the app. */
	const groupedSecret = $derived(setup?.secret.match(/.{1,4}/g)?.join(' ') ?? '');

	function keepOpen(event: Event) {
		if (locked) event.preventDefault();
	}

	function focusFirst(event: Event) {
		event.preventDefault();
		passwordInput?.focus();
	}

	function errorText(error: unknown): string {
		if (!(error instanceof ApiError)) return m.err_generic();
		switch (error.code) {
			case 'wrong_password':
				return m.twofa_error_password();
			case 'invalid_code':
				return m.twofa_error_code();
			case 'vault_locked':
				return m.twofa_error_vault();
			case 'code_unavailable':
				return m.twofa_error_unavailable();
			case 'rate_limited':
				return m.login_code_rate();
			case 'network':
				return m.err_network();
			default:
				return m.err_generic();
		}
	}

	async function showCodes(list: string[]) {
		codes = list;
		step = 'codes';
		ondone?.();
		await tick();
		copyButton?.focus();
	}

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (!ready) return;
		busy = true;
		problem = null;
		try {
			if (step === 'scan') {
				const { recoveryCodes } = await api.twoFactorEnable(code.trim());
				setup = null;
				code = '';
				toast.success(m.twofa_turned_on());
				await showCodes(recoveryCodes);
			} else if (mode === 'setup') {
				setup = await api.twoFactorSetup(password);
				password = '';
				step = 'scan';
				await tick();
				codeInput?.focus();
			} else if (mode === 'codes') {
				const { recoveryCodes } = await api.twoFactorRecoveryCodes(password, code.trim());
				password = '';
				code = '';
				await showCodes(recoveryCodes);
			} else {
				await api.twoFactorDisable(password, code.trim());
				open = false;
				toast.success(m.twofa_turned_off());
				ondone?.();
			}
		} catch (error) {
			// A session that used its tries of the current password is closed
			// (401): leave the dialog and go back to the sign-in.
			if (error instanceof ApiError && error.status === 401) {
				open = false;
				session.expire();
				return;
			}
			problem = errorText(error);
			if (step === 'scan' || (error instanceof ApiError && error.code === 'invalid_code')) {
				code = '';
				codeInput?.focus();
			} else {
				password = '';
				passwordInput?.focus();
			}
		} finally {
			busy = false;
		}
	}

	async function copy() {
		try {
			await navigator.clipboard.writeText(codes.join('\n'));
			copied = true;
		} catch {
			// No clipboard here (plain HTTP): the codes stay on screen to write down.
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content
		onOpenAutoFocus={focusFirst}
		onEscapeKeydown={keepOpen}
		onInteractOutside={keepOpen}
		showCloseButton={step !== 'codes'}
	>
		<Dialog.Header>
			<Dialog.Title>{title}</Dialog.Title>
			<Dialog.Description>{intro}</Dialog.Description>
		</Dialog.Header>

		{#if step === 'codes'}
			<ol
				class="grid grid-cols-2 gap-x-6 gap-y-1.5 rounded-lg border border-border-strong p-3 font-mono text-base tabular-nums"
				aria-label={m.twofa_codes_title()}
			>
				{#each codes as recovery (recovery)}
					<li class="select-all">{recovery}</li>
				{/each}
			</ol>
			<Dialog.Footer>
				<Button bind:ref={copyButton} type="button" variant="secondary" onclick={copy}>
					<CopyIcon aria-hidden="true" />
					{copied ? m.twofa_codes_copied() : m.twofa_codes_copy()}
				</Button>
				<Button type="button" variant="primary" onclick={() => (open = false)}>
					{m.twofa_codes_done()}
				</Button>
			</Dialog.Footer>
		{:else}
			<form class="grid gap-4" novalidate onsubmit={submit}>
				{#if step === 'scan' && setup}
					<img
						src={setup.qr}
						alt={m.twofa_qr_alt()}
						class="mx-auto size-48 rounded-md bg-white"
						width="192"
						height="192"
					/>
					<div class="text-sm">
						<p class="text-muted-foreground">{m.twofa_secret_label()}</p>
						<code class="mt-1 block font-mono text-base break-words select-all">
							{groupedSecret}
						</code>
					</div>
					<Field
						id="twofa-code"
						label={m.twofa_field_code()}
						hint={m.twofa_code_hint()}
						bind:value={code}
						bind:ref={codeInput}
						inputmode="numeric"
						autocomplete="one-time-code"
						maxlength={7}
						inputClass="font-mono tracking-wider"
					/>
				{:else}
					<Field
						id="twofa-password"
						label={m.field_password()}
						bind:value={password}
						bind:ref={passwordInput}
						password
						autocomplete="current-password"
					/>
					{#if mode !== 'setup'}
						<Field
							id="twofa-code"
							label={m.twofa_field_code_or_recovery()}
							bind:value={code}
							bind:ref={codeInput}
							autocomplete="one-time-code"
							autocapitalize="characters"
							spellcheck={false}
							inputClass="font-mono tracking-wider"
						/>
					{/if}
				{/if}

				{#if problem}
					<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
						<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
						<span>{problem}</span>
					</p>
				{/if}

				<Dialog.Footer>
					<Dialog.Close
						type="button"
						class={buttonVariants({ variant: 'ghost' })}
						disabled={busy}
					>
						{m.action_cancel()}
					</Dialog.Close>
					<Button
						type="submit"
						variant={mode === 'disable' ? 'destructive' : 'primary'}
						disabled={!ready}
						loading={busy}
					>
						{step === 'scan'
							? m.twofa_turn_on()
							: mode === 'disable'
								? m.twofa_turn_off()
								: m.twofa_continue()}
					</Button>
				</Dialog.Footer>
			</form>
		{/if}
	</Dialog.Content>
</Dialog.Root>
