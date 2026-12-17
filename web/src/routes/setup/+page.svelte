<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import { onMount, untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { toast } from 'svelte-sonner';
	import {
		api,
		ApiError,
		MOCK_API,
		type CheckFinding,
		type FieldErrors,
		type Mount,
		type TestStorageRequest
	} from '#lib/api/index.ts';
	import { MOCK_SETUP_CODE } from '#lib/api/mock.ts';
	import { isOriginRefused, originRefusedMessage } from '#lib/api/origin-refused.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { fieldMessage } from '#lib/auth/messages.ts';
	import { normalizeSetupCode, validateSetupCode } from '#lib/auth/rules.ts';
	import AuthCard from '#lib/components/auth/AuthCard.svelte';
	import AccountStep from '#lib/components/setup/AccountStep.svelte';
	import CodeStep from '#lib/components/setup/CodeStep.svelte';
	import ModeStep from '#lib/components/setup/ModeStep.svelte';
	import RestoreFlow from '#lib/components/setup/RestoreFlow.svelte';
	import AudienceStep from '#lib/components/setup/AudienceStep.svelte';
	import StorageStep from '#lib/components/setup/StorageStep.svelte';
	import SummaryStep from '#lib/components/setup/SummaryStep.svelte';
	import Deferred from '#lib/components/app/Deferred.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { createBlock } from '#lib/setup/block.ts';
	import {
		buildRequest,
		usesS3,
		usesMounts,
		usesManaged,
		defaultForm,
		firstStepWithErrors,
		STEPS,
		validateAll,
		checkStep
	} from '#lib/setup/model.ts';

	/*
	 * The first-run wizard: the setup code from the logs, four steps, then a
	 * "ready" screen. Everything typed lives in `form`, so going back and
	 * forth loses nothing, even when a restart of Orrby asks for its new
	 * code. Errors of the browser's rules and of the server's 422 share one
	 * vocabulary: the API's field names.
	 */
	const LABELS = [
		m.setup_step_account,
		m.setup_step_audience,
		m.setup_step_storage,
		m.setup_step_summary
	];

	const form = $state(defaultForm());
	/* After the code: a new server, or the restore of a backup (1.4, #23). */
	let flow = $state<'choose' | 'new' | 'restore'>('choose');
	let step = $state(0);
	let direction = $state(1);
	let done = $state(false);
	let touched = $state<Record<string, boolean>>({});
	let serverErrors = $state<FieldErrors>({});
	let submitting = $state(false);
	let submitError = $state<string | null>(null);
	/** The lines of the S3 test the server refused the setup with (422 `storage_test_failed`). */
	let submitFindings = $state<CheckFinding[]>([]);
	let mountList = $state<{ status: 'idle' | 'loading' | 'ready' | 'error'; items: Mount[] }>({
		status: 'idle',
		items: []
	});
	let container = $state<HTMLElement>();
	let readyHeading = $state<HTMLElement>();

	/* The setup code: as typed, and whether the server accepted it. */
	let code = $state('');
	let codeOk = $state(false);
	let codeTouched = $state(false);
	let codeProblem = $state<string | null>(null);
	let checkingCode = $state(false);

	/* Under `npm run dev:mock`, `?step=3` (and `&mode=both`) opens an inner step, prefilled. */
	if (MOCK_API) {
		const params = page.url.searchParams;
		const target = Number(params.get('step'));
		if (target >= 2) {
			form.username = 'alex';
			form.password = 'Tr0ub4dor&3xyz';
		}
		const mode = params.get('mode');
		if (mode === 'both' || mode === 'mounted') {
			form.mode = mode;
			form.mounts = [
				{ path: '/mnt/photos', readOnly: true },
				{ path: '/mnt/media', readOnly: false }
			];
		}
		if (target >= 1 && target <= 5) {
			code = MOCK_SETUP_CODE;
			codeOk = true;
			flow = 'new';
		}
		// `?choose=1`: the choice after the code; `?restore=<state>`: the restore (`&stage=passphrase|summary`).
		if (params.get('choose') || params.get('restore')) {
			code = MOCK_SETUP_CODE;
			codeOk = true;
			flow = params.get('restore') ? 'restore' : 'choose';
		}
		if (target >= 1 && target <= 4) step = target - 1;
		if (target === 5) done = true;
	}

	const clientErrors = $derived(validateAll(form));
	const codeError = $derived.by(() => {
		const problem = codeTouched ? validateSetupCode(code) : null;
		return problem ? fieldMessage('code', problem) : null;
	});

	function errorFor(field: string): string | null {
		const code = serverErrors[field] ?? (touched[field] ? clientErrors[field] : undefined);
		return code ? fieldMessage(field, code) : null;
	}
	function touch(field: string) {
		touched[field] = true;
	}
	function edit(field: string) {
		delete serverErrors[field];
	}

	function goTo(index: number) {
		direction = index > step ? 1 : -1;
		step = index;
		submitError = null;
	}

	/** Set when a refusal of the server sends the wizard back to a step: the focus goes to the refused field. */
	let focusInvalidOnStep = false;

	function focusFirstInvalid() {
		queueMicrotask(() =>
			container?.querySelector<HTMLElement>('[aria-invalid="true"], [data-invalid]')?.focus()
		);
	}

	async function next() {
		const id = STEPS[step];
		const errors = checkStep(id, form);
		if (Object.keys(errors).length > 0) {
			for (const field of Object.keys(errors)) touch(field);
			focusFirstInvalid();
			return;
		}
		if (id === 'summary') await submit();
		else goTo(step + 1);
	}

	async function alreadyDone() {
		toast.error(m.setup_already_done());
		await session.load(true);
		await goto(resolve('/(app)'));
	}

	/** The text for a 429: too many wrong codes or setup attempts. */
	function rateMessage(error: ApiError): string {
		return m.setup_rate({ minutes: Math.ceil((error.retryAfter ?? 900) / 60) });
	}

	/** The text for a refused setup code. */
	function codeErrorMessage(error: unknown): string {
		if (isOriginRefused(error)) return originRefusedMessage('request');
		if (error instanceof ApiError) {
			if (error.code === 'setup_code_invalid') return m.setup_code_wrong();
			if (error.code === 'setup_code_expired') return m.setup_code_expired();
			if (error.code === 'rate_limited') return rateMessage(error);
			if (error.code === 'network') return m.err_network();
		}
		return m.err_generic();
	}

	/*
	 * Checks the typed code. A link may bring another code while one is being
	 * checked: the answer then belongs to the old code, so the new one is
	 * checked in turn.
	 */
	async function verifyCode() {
		if (checkingCode) return;
		codeTouched = true;
		if (validateSetupCode(code)) {
			focusFirstInvalid();
			return;
		}
		const sent = normalizeSetupCode(code);
		const changed = () => normalizeSetupCode(code) !== sent;
		checkingCode = true;
		codeProblem = null;
		try {
			await api.verifySetupCode(sent);
			if (!changed()) codeOk = true;
		} catch (error) {
			if (changed()) return;
			if (error instanceof ApiError && error.code === 'setup_done') {
				await alreadyDone();
				return;
			}
			codeProblem = codeErrorMessage(error);
			queueMicrotask(() => container?.querySelector<HTMLElement>('#setup-code')?.focus());
		} finally {
			checkingCode = false;
			if (changed()) void verifyCode();
		}
	}

	/*
	 * A setup call refused the code in mid-wizard: Orrby restarted and printed
	 * a new one, or the code was over an hour old (`expired`) and Orrby printed
	 * a new one. Back to the code screen, with the answers kept.
	 */
	function codeLost(expired = false) {
		codeOk = false;
		flow = 'choose';
		code = '';
		codeTouched = false;
		codeProblem = expired ? m.setup_code_expired_kept() : m.setup_code_changed();
		if (mountList.status === 'error') mountList.status = 'idle';
	}

	/*
	 * Runs a setup call with the code. A refused code goes back to the code
	 * screen; a setup finished elsewhere goes to the app, unless the caller
	 * expects it (`expectDone`: the restore, whose own restart ends the setup,
	 * shows its end screen first). The error is rethrown either way, for the
	 * caller's own message.
	 */
	async function withCode<T>(
		call: (code: string) => Promise<T>,
		options: { expectDone?: boolean } = {}
	): Promise<T> {
		try {
			return await call(normalizeSetupCode(code));
		} catch (error) {
			if (
				error instanceof ApiError &&
				(error.code === 'setup_code_invalid' || error.code === 'setup_code_expired')
			)
				codeLost(error.code === 'setup_code_expired');
			if (error instanceof ApiError && error.code === 'setup_done' && !options.expectDone)
				void alreadyDone();
			throw error;
		}
	}

	async function submit() {
		if (block !== 'none') return;
		submitting = true;
		submitError = null;
		submitFindings = [];
		try {
			const { user } = await withCode((code) => api.setup(code, buildRequest(form)));
			session.completeSetup(user);
			direction = 1;
			done = true;
		} catch (error) {
			if (error instanceof ApiError && error.code === 'validation' && error.fields) {
				serverErrors = error.fields;
				for (const field of Object.keys(error.fields)) touch(field);
				const index = firstStepWithErrors(error.fields);
				if (index === null) submitError = m.err_generic();
				else if (index === step) focusFirstInvalid();
				else {
					// Back to the step of the refused field (a password among the
					// most used is only known here), with the focus in that field.
					focusInvalidOnStep = true;
					goTo(index);
				}
			} else if (error instanceof ApiError && error.code === 'storage_test_failed') {
				// Nothing was created: show what the test found, and the way back to the step.
				submitFindings = error.findings ?? [];
				submitError = m.setup_create_storage_failed();
			} else if (
				error instanceof ApiError &&
				(error.code === 'setup_code_invalid' ||
					error.code === 'setup_code_expired' ||
					error.code === 'setup_done')
			) {
				// withCode() already went back to the code screen, or to the app.
			} else if (error instanceof ApiError && error.code === 'rate_limited') {
				submitError = rateMessage(error);
			} else if (error instanceof ApiError && error.code === 'network') {
				submitError = m.err_network();
			} else if (isOriginRefused(error)) {
				submitError = originRefusedMessage('request');
			} else {
				submitError = m.err_generic();
			}
		} finally {
			submitting = false;
		}
	}

	async function loadMounts() {
		mountList.status = 'loading';
		try {
			mountList.items = (await withCode((code) => api.setupMounts(code))).mounts;
			mountList.status = 'ready';
		} catch (error) {
			const lost =
				error instanceof ApiError &&
				(error.code === 'setup_code_invalid' || error.code === 'setup_code_expired');
			mountList.status = lost ? 'idle' : 'error';
			if (error instanceof ApiError && error.code === 'rate_limited') {
				toast.error(rateMessage(error));
			}
		}
	}

	/** A 422 of the test names `s3.<field>`; the wizard's fields are `storage.s3.<field>`. */
	function showS3FieldErrors(fields: FieldErrors) {
		for (const [field, code] of Object.entries(fields)) {
			serverErrors[`storage.${field}`] = code;
			touch(`storage.${field}`);
		}
		focusFirstInvalid();
	}

	const testStorage = (request: TestStorageRequest) =>
		withCode((code) => api.testStorage(code, request)).catch((error: unknown) => {
			if (error instanceof ApiError && error.code === 'rate_limited') {
				toast.error(rateMessage(error));
			}
			if (error instanceof ApiError && error.code === 'validation' && error.fields) {
				showS3FieldErrors(error.fields);
			}
			throw error;
		});

	/*
	 * The checkup of the recap step: run when the step opens and again when
	 * the storage choice has changed, or on "Run the checkup again". An answer
	 * that comes after the choice changed belongs to the old choice and is dropped.
	 */
	let checkup = $state<{
		status: 'idle' | 'loading' | 'ready' | 'error';
		findings: CheckFinding[];
		checkedAt: string;
		/** The storage choice the findings are about. */
		key: string;
	}>({ status: 'idle', findings: [], checkedAt: '', key: '' });

	const checkupKey = $derived(
		JSON.stringify([
			usesManaged(form) && usesS3(form)
				? ['s3', form.s3]
				: [usesManaged(form) ? 'local' : 'none'],
			// The folders are part of the choice: another folder, another bilan.
			usesMounts(form) ? form.mounts : []
		])
	);

	/* Whether the button may be pressed: an S3 choice needs a checkup without problem on S3. */
	const block = $derived(createBlock(usesS3(form), checkup, checkupKey));

	async function runCheckup() {
		const key = checkupKey;
		checkup.status = 'loading';
		checkup.key = key;
		try {
			const report = await withCode((code) =>
				api.setupCheckup(code, {
					backend: usesManaged(form) ? form.backend : 'local',
					...(usesManaged(form) && usesS3(form) ? { s3: { ...form.s3 } } : {}),
					...(usesMounts(form)
						? { mounts: form.mounts.map(({ path, readOnly }) => ({ path, readOnly })) }
						: {})
				})
			);
			if (checkup.key !== key) return;
			checkup.findings = report.findings;
			checkup.checkedAt = report.checkedAt;
			checkup.status = 'ready';
		} catch (error) {
			if (checkup.key !== key) return;
			if (error instanceof ApiError && error.code === 'rate_limited') {
				toast.error(rateMessage(error));
			}
			checkup.status = 'error';
		}
	}

	$effect(() => {
		if (!codeOk || done || STEPS[step] !== 'summary') return;
		// Read here so a change of choice runs it again; the call itself is untracked.
		const key = checkupKey;
		if (checkup.key === key && checkup.status !== 'idle') return;
		untrack(() => void runCheckup());
	});

	/** The restore is done and the server answers again: to the sign-in. */
	async function restored() {
		await session.load(true);
		await goto(resolve('/login'));
	}

	/*
	 * The link in the logs (ORRBY_BASE_URL set) carries the code in the
	 * fragment: drop it from the address bar, fill it in, check it. Pasted
	 * into a tab already on /setup, the link only changes the hash; pasted
	 * after a restart, it brings a new code to check in mid-wizard.
	 */
	function codeFromLink() {
		const match = /^#code=([A-Za-z0-9-]{1,32})$/.exec(location.hash);
		if (!match) return;
		void goto(resolve('/setup'), { replace: true, shallow: true });
		const linked = match[1];
		if (done || (codeOk && normalizeSetupCode(linked) === normalizeSetupCode(code))) return;
		code = linked;
		codeOk = false;
		void verifyCode();
	}
	onMount(codeFromLink);

	/*
	 * Focus goes to the first field of each step, or to its title when it has
	 * none (the summary), and to the title when done.
	 */
	$effect(() => {
		void step;
		void codeOk;
		void flow;
		const invalid = focusInvalidOnStep;
		focusInvalidOnStep = false;
		if (done) readyHeading?.focus();
		else
			(
				(invalid
					? container?.querySelector<HTMLElement>('[aria-invalid="true"], [data-invalid]')
					: null) ??
				container?.querySelector<HTMLElement>('[data-autofocus]') ??
				container?.querySelector<HTMLElement>('#step-title')
			)?.focus({ preventScroll: true });
	});
</script>

<svelte:window onhashchange={codeFromLink} />

<svelte:head>
	<title>{m.setup_page_title()}</title>
</svelte:head>

<AuthCard wide>
	{#if done}
		<div
			class="step flex flex-col items-center gap-3 py-4 text-center"
			class:back={direction < 0}
		>
			<CircleCheckIcon class="size-12 text-success" aria-hidden="true" />
			<h1 bind:this={readyHeading} tabindex="-1" class="text-2xl font-bold outline-none">
				{m.setup_ready_title()}
			</h1>
			<p class="max-w-sm text-muted-foreground">{m.setup_ready_text()}</p>
			{#if usesS3(form) && form.encrypt}
				<!-- 1.12.0: the recovery key first, loaded only when the encryption was chosen (see Deferred). -->
				<Deferred
					now
					load={() => import('#lib/components/setup/EncryptDone.svelte')}
					props={{ onopen: () => goto(resolve('/(app)')) }}
				/>
			{:else}
				<Button class="mt-3" onclick={() => goto(resolve('/(app)'))}>
					{m.setup_ready_open()}
				</Button>
			{/if}
		</div>
	{:else if !codeOk}
		<h1 class="sr-only">{m.setup_title()}</h1>
		<form
			novalidate
			bind:this={container}
			onsubmit={(event) => {
				event.preventDefault();
				void verifyCode();
			}}
		>
			<div class="step">
				<CodeStep
					bind:code
					error={codeError}
					problem={codeProblem}
					touch={() => (codeTouched = true)}
					edit={() => (codeProblem = null)}
				/>
			</div>
			<div class="mt-8 flex justify-end">
				<Button type="submit" loading={checkingCode}>{m.action_continue()}</Button>
			</div>
		</form>
	{:else if flow === 'choose'}
		<h1 class="sr-only">{m.setup_title()}</h1>
		<div bind:this={container} class="step">
			<ModeStep choose={(chosen) => (flow = chosen)} />
		</div>
	{:else if flow === 'restore'}
		<h1 class="sr-only">{m.setup_title()}</h1>
		<RestoreFlow
			run={withCode}
			onback={() => (flow = 'choose')}
			onready={restored}
			prefill={MOCK_API
				? ((['passphrase', 'summary'] as const).find(
						(stage) => page.url.searchParams.get('stage') === stage
					) ?? null)
				: null}
		/>
	{:else}
		<h1 class="sr-only">{m.setup_title()}</h1>
		<ol class="mb-6 flex items-center gap-2" aria-label={m.setup_steps_label()}>
			{#each LABELS as label, index (index)}
				<li
					class="flex items-center gap-2 not-last:flex-1 not-last:after:h-px not-last:after:min-w-3 not-last:after:flex-1 not-last:after:bg-border-strong"
					aria-current={index === step ? 'step' : undefined}
				>
					<span
						class={[
							'grid size-7 shrink-0 place-items-center rounded-full text-sm font-bold',
							index < step && 'bg-primary text-primary-foreground',
							index === step &&
								'bg-primary-soft text-primary-ink ring-2 ring-primary',
							index > step &&
								'bg-secondary text-muted-foreground ring-1 ring-border-strong'
						]}
					>
						{#if index < step}
							<CheckIcon class="size-4" aria-hidden="true" />
							<span class="sr-only">{m.setup_step_done()}</span>
						{:else}
							{index + 1}
						{/if}
					</span>
					<span
						class={[
							'text-base whitespace-nowrap',
							index === step
								? 'hidden font-semibold sm:inline'
								: 'hidden text-muted-foreground md:inline'
						]}
					>
						{label()}
					</span>
				</li>
			{/each}
		</ol>
		<p class="-mt-3 mb-6 text-sm font-semibold sm:sr-only" role="status">
			{m.setup_step_announce({
				current: step + 1,
				total: STEPS.length,
				name: LABELS[step]()
			})}
		</p>

		<form
			novalidate
			bind:this={container}
			onsubmit={(event) => {
				event.preventDefault();
				void next();
			}}
		>
			{#key step}
				<div class="step" class:back={direction < 0}>
					{#if step === 0}
						<AccountStep {form} {errorFor} {touch} {edit} />
					{:else if step === 1}
						<AudienceStep {form} />
					{:else if step === 2}
						<StorageStep
							{form}
							{mountList}
							{loadMounts}
							{testStorage}
							{errorFor}
							{touch}
							{edit}
						/>
					{:else}
						<SummaryStep
							{form}
							{goTo}
							error={submitError}
							findings={submitFindings}
							{checkup}
							{block}
							{runCheckup}
						/>
					{/if}
				</div>
			{/key}

			<div class="mt-8 flex items-center justify-between gap-3">
				{#if step > 0}
					<Button variant="ghost" onclick={() => goTo(step - 1)} disabled={submitting}>
						{m.action_back()}
					</Button>
				{:else}
					<Button variant="ghost" onclick={() => (flow = 'choose')}>
						{m.action_back()}
					</Button>
				{/if}
				<Button
					type="submit"
					loading={submitting}
					disabled={step === STEPS.length - 1 && block !== 'none'}
					aria-describedby={step === STEPS.length - 1 && block !== 'none'
						? 'create-blocked'
						: undefined}
				>
					{step === STEPS.length - 1 ? m.setup_create() : m.action_continue()}
				</Button>
			</div>
		</form>
	{/if}
</AuthCard>

<style>
	/* A short slide in the direction of travel: transform and opacity only. */
	.step {
		--from: 24px;
		animation: step-in var(--duration-slow) var(--easing-out) both;
	}
	.step.back {
		--from: -24px;
	}
	@keyframes step-in {
		from {
			opacity: 0;
			transform: translateX(var(--from));
		}
		to {
			opacity: 1;
			transform: none;
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.step {
			animation-name: step-fade;
			animation-duration: var(--duration-fast);
		}
		@keyframes step-fade {
			from {
				opacity: 0;
			}
			to {
				opacity: 1;
			}
		}
	}
</style>
