<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import EyeIcon from '@lucide/svelte/icons/eye';
	import EyeOffIcon from '@lucide/svelte/icons/eye-off';
	import type { HTMLInputAttributes } from 'svelte/elements';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { passwordStrength } from '#lib/auth/rules.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * A labelled text field with its hint and its error. The error and the
	 * hint are tied to the input with aria-describedby. With `password` it
	 * gets a show/hide toggle; with `strengthFor` (the username, possibly
	 * empty) it also shows the strength meter, in words and not colour alone.
	 */
	type Props = Omit<HTMLInputAttributes, 'id' | 'value' | 'type' | 'children' | 'files'> & {
		id: string;
		label: string;
		value?: string;
		error?: string | null;
		hint?: string;
		password?: boolean;
		strengthFor?: string;
		ref?: HTMLInputElement | null;
		/** Classes for the input itself; `class` styles the whole field (label, hint, error). */
		inputClass?: string;
	};

	let {
		id,
		label,
		value = $bindable(''),
		error = null,
		hint,
		password = false,
		strengthFor,
		ref = $bindable(null),
		class: className,
		inputClass,
		'aria-describedby': extraDescribedBy,
		...rest
	}: Props = $props();

	let revealed = $state(false);

	const strength = $derived(
		strengthFor !== undefined && value ? passwordStrength(value, strengthFor) : null
	);
	const describedBy = $derived(
		[
			hint ? `${id}-hint` : null,
			strength ? `${id}-strength` : null,
			error ? `${id}-error` : null,
			// Ids passed by the page (a form-level error) add to the field's own.
			extraDescribedBy ?? null
		]
			.filter(Boolean)
			.join(' ') || undefined
	);
	const WORDS = { weak: m.strength_weak, fair: m.strength_fair, strong: m.strength_strong };
	const FILLED = { weak: 1, fair: 2, strong: 3 };
	const TONE = {
		weak: { bar: 'bg-warning', text: 'text-warning' },
		fair: { bar: 'bg-primary', text: 'text-primary-ink' },
		strong: { bar: 'bg-success', text: 'text-success' }
	};
</script>

<div class={cn('flex flex-col gap-1.5', className)}>
	<label for={id} class="text-base font-semibold">{label}</label>
	<div class="relative">
		<Input
			{id}
			bind:ref
			bind:value
			type={password && !revealed ? 'password' : 'text'}
			aria-invalid={error ? 'true' : undefined}
			aria-describedby={describedBy}
			class={cn(password && 'pe-11', inputClass)}
			{...rest}
		/>
		{#if password}
			<button
				type="button"
				class="absolute inset-y-0 end-0 grid w-10 cursor-pointer place-items-center rounded-e-md text-muted-foreground hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/40 focus-visible:outline-none pointer-coarse:w-11"
				aria-pressed={revealed}
				aria-label={revealed ? m.password_hide() : m.password_show()}
				onclick={() => (revealed = !revealed)}
			>
				{#if revealed}
					<EyeOffIcon class="size-4" aria-hidden="true" />
				{:else}
					<EyeIcon class="size-4" aria-hidden="true" />
				{/if}
			</button>
		{/if}
	</div>
	{#if hint}
		<p id="{id}-hint" class="text-sm text-muted-foreground">{hint}</p>
	{/if}
	{#if strength}
		<div id="{id}-strength" class="flex items-center gap-3">
			<span class="flex flex-1 gap-1" aria-hidden="true">
				{#each [1, 2, 3] as bar (bar)}
					<span
						class={cn(
							'h-1.5 flex-1 rounded-full',
							bar <= FILLED[strength.level]
								? TONE[strength.level].bar
								: 'bg-border-strong'
						)}
					></span>
				{/each}
			</span>
			<span class={cn('text-sm font-semibold', TONE[strength.level].text)}>
				{m.strength_summary({ level: WORDS[strength.level]() })}
			</span>
		</div>
	{/if}
	{#if error}
		<p id="{id}-error" class="flex items-start gap-1.5 text-sm text-destructive">
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			<span>{error}</span>
		</p>
	{/if}
</div>
