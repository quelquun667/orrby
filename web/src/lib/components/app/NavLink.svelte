<script lang="ts">
	import type { Component } from 'svelte';
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import { cn } from '#lib/utils.ts';

	/*
	 * A link of the sidebar. With the sidebar collapsed only the icon stays,
	 * and a tooltip on the right gives the name back.
	 */
	let {
		href,
		label,
		icon: Icon,
		current = false,
		collapsed = false,
		tall = false,
		onclick,
		status,
		badge,
		dot,
		class: className
	}: {
		href: string;
		label: string;
		icon: Component<{ class?: string; 'aria-hidden'?: 'true' }>;
		current?: boolean;
		collapsed?: boolean;
		/** 48 px rows, for the touch drawer. */
		tall?: boolean;
		onclick?: () => void;
		/** The state of the place (a mounted space): an icon and a word next to the name. */
		status?: {
			label: string;
			icon: Component<{ class?: string; 'aria-hidden'?: 'true' }>;
			tone: string;
			spin?: boolean;
		};
		/** A count next to the name (overdue reminders), with the words that say it. */
		badge?: { count: number; label: string };
		/** A dot next to the name (a new version is out), with the words that say it. */
		dot?: string;
		class?: string;
	} = $props();

	const classes = $derived(
		cn(
			'group relative flex w-full items-center gap-3 rounded-md px-2.5 font-medium text-foreground transition-colors duration-(--duration-fast) hover:bg-accent aria-[current=page]:bg-primary-soft aria-[current=page]:font-semibold aria-[current=page]:text-primary-ink',
			tall ? 'h-12' : 'h-10',
			collapsed && 'justify-center px-0',
			className
		)
	);
</script>

{#snippet content()}
	<Icon
		class="size-5 shrink-0 text-muted-foreground group-aria-[current=page]:text-primary-ink"
		aria-hidden="true"
	/>
	<span class={cn('truncate', collapsed && 'sr-only')}>{label}</span>
	{#if badge}
		<span
			class={cn(
				'rounded-full bg-destructive text-xs font-semibold text-white tabular-nums',
				collapsed ? 'absolute end-1 top-1 min-w-4 px-1 text-center' : 'ms-auto px-1.5'
			)}
			data-slot="nav-badge"
			aria-hidden="true"
		>
			{badge.count > 99 ? '99+' : badge.count}
		</span>
		<span class="sr-only">{badge.label}</span>
	{/if}
	{#if dot}
		<span
			class={cn(
				'size-2.5 shrink-0 rounded-full bg-primary ring-2 ring-background',
				collapsed ? 'absolute end-1.5 top-1.5' : 'ms-auto'
			)}
			data-slot="nav-dot"
			aria-hidden="true"
		></span>
		<span class="sr-only">{dot}</span>
	{/if}
	{#if status}
		{#if collapsed}
			<status.icon
				class={cn(
					'absolute end-1 top-1 size-3.5',
					status.tone,
					status.spin && 'animate-spin motion-reduce:animate-none'
				)}
				aria-hidden="true"
			/>
			<span class="sr-only">{status.label}</span>
		{:else}
			<span
				class={cn(
					'ms-auto flex shrink-0 items-center gap-1 text-sm font-normal',
					status.tone
				)}
			>
				<status.icon
					class={cn('size-3.5', status.spin && 'animate-spin motion-reduce:animate-none')}
					aria-hidden="true"
				/>
				{status.label}
			</span>
		{/if}
	{/if}
{/snippet}

<!-- The links point to placeholders: their pages come in later issues. -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
{#if collapsed}
	<Tooltip.Root>
		<Tooltip.Trigger>
			{#snippet child({ props })}
				<a
					{...props}
					{href}
					{onclick}
					class={classes}
					aria-current={current ? 'page' : undefined}
				>
					{@render content()}
				</a>
			{/snippet}
		</Tooltip.Trigger>
		<Tooltip.Content side="right">
			{status ? `${label} · ${status.label}` : dot ? `${label} · ${dot}` : label}
		</Tooltip.Content>
	</Tooltip.Root>
{:else}
	<a {href} {onclick} class={classes} aria-current={current ? 'page' : undefined}>
		{@render content()}
	</a>
{/if}
<!-- eslint-enable svelte/no-navigation-without-resolve -->
