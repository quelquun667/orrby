<script lang="ts">
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import InfoIcon from '@lucide/svelte/icons/info';
	import Loader2Icon from '@lucide/svelte/icons/loader-2';
	import OctagonXIcon from '@lucide/svelte/icons/octagon-x';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { MediaQuery } from 'svelte/reactivity';
	import { Toaster as Sonner, type ToasterProps } from 'svelte-sonner';
	import { theme } from '#lib/theme/theme.svelte.ts';

	let { toastOptions, ...restProps }: ToasterProps = $props();

	// Bottom right on desktop, bottom centre on phones.
	const wide = new MediaQuery('min-width: 640px');
</script>

<Sonner
	theme={theme.resolved}
	position={wide.current ? 'bottom-right' : 'bottom-center'}
	toastOptions={{
		unstyled: true,
		...toastOptions,
		classes: {
			toast: 'flex w-full items-center gap-3 rounded-lg border border-border bg-popover p-4 text-base text-popover-foreground shadow-overlay',
			title: 'font-semibold',
			description: 'text-sm text-muted-foreground',
			icon: 'flex shrink-0',
			content: 'flex min-w-0 flex-1 flex-col gap-0.5',
			success: 'border-success [&_[data-icon]]:text-success',
			error: 'border-destructive [&_[data-icon]]:text-destructive',
			warning: '[&_[data-icon]]:text-warning',
			actionButton:
				'inline-flex h-8 shrink-0 cursor-pointer items-center rounded-md px-3 text-sm font-semibold text-primary-ink hover:bg-primary-soft pointer-coarse:h-11',
			cancelButton:
				'inline-flex h-8 shrink-0 cursor-pointer items-center rounded-md px-3 text-sm font-semibold text-muted-foreground hover:bg-accent pointer-coarse:h-11',
			...toastOptions?.classes
		}
	}}
	{...restProps}
>
	{#snippet loadingIcon()}
		<Loader2Icon class="size-4 animate-spin motion-reduce:animate-pulse" />
	{/snippet}
	{#snippet successIcon()}
		<CircleCheckIcon class="size-4" />
	{/snippet}
	{#snippet errorIcon()}
		<OctagonXIcon class="size-4" />
	{/snippet}
	{#snippet infoIcon()}
		<InfoIcon class="size-4" />
	{/snippet}
	{#snippet warningIcon()}
		<TriangleAlertIcon class="size-4" />
	{/snippet}
</Sonner>
