<script lang="ts" module>
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import type { HTMLAnchorAttributes, HTMLButtonAttributes } from 'svelte/elements';
	import { state_loading } from '#lib/paraglide/messages.js';
	import { cn, type WithElementRef } from '#lib/utils.ts';
	import { buttonVariants, type ButtonSize, type ButtonVariant } from './variants.ts';

	export type ButtonProps = WithElementRef<HTMLButtonAttributes> &
		WithElementRef<HTMLAnchorAttributes> & {
			variant?: ButtonVariant;
			size?: ButtonSize;
			/** Shows a spinner in place of the content; the button keeps its width. */
			loading?: boolean;
			/** Screen-reader text for the spinner. */
			loadingLabel?: string;
		};
</script>

<script lang="ts">
	let {
		class: className,
		variant = 'primary',
		size = 'default',
		loading = false,
		loadingLabel = state_loading(),
		ref = $bindable(null),
		href = undefined,
		type = 'button',
		disabled,
		onclick,
		children,
		...restProps
	}: ButtonProps = $props();

	const classes = $derived(cn(buttonVariants({ variant, size }), className));

	// A busy button stays focusable but ignores activation.
	function guard(event: MouseEvent & { currentTarget: EventTarget & HTMLElement }) {
		if (loading) {
			event.preventDefault();
			return;
		}
		(onclick as ((e: typeof event) => void) | undefined)?.(event);
	}
</script>

{#snippet content()}
	<span class={['contents', loading && 'invisible']}>{@render children?.()}</span>
	{#if loading}
		<span class="absolute inset-0 grid place-items-center">
			<Loader2Icon
				class="size-4 animate-spin motion-reduce:animate-pulse"
				aria-hidden="true"
			/>
			<span class="sr-only">{loadingLabel}</span>
		</span>
	{/if}
{/snippet}

{#if href}
	<!-- The caller passes an already resolved href (resolve() from $app/paths, or an external URL). -->
	<!-- eslint-disable svelte/no-navigation-without-resolve -->
	<a
		bind:this={ref}
		data-slot="button"
		class={classes}
		href={disabled ? undefined : href}
		aria-disabled={disabled || loading || undefined}
		aria-busy={loading || undefined}
		role={disabled ? 'link' : undefined}
		tabindex={disabled ? -1 : undefined}
		onclick={guard}
		{...restProps}
	>
		{@render content()}
	</a>
	<!-- eslint-enable svelte/no-navigation-without-resolve -->
{:else}
	<button
		bind:this={ref}
		data-slot="button"
		class={classes}
		{type}
		{disabled}
		aria-busy={loading || undefined}
		onclick={guard}
		{...restProps}
	>
		{@render content()}
	</button>
{/if}
