<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import LoaderCircleIcon from '@lucide/svelte/icons/loader-circle';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import UnplugIcon from '@lucide/svelte/icons/unplug';
	import type { Component } from 'svelte';
	import type { MountState } from '#lib/api/types.ts';
	import { STATE_TEXT } from '#lib/storage/mounts.ts';
	import { cn } from '#lib/utils.ts';

	/*
	 * The state of a mounted space: an icon and the state in words, never the
	 * colour alone. A scan in progress turns, unless the person asked for less
	 * motion.
	 */
	let { state, class: className }: { state: MountState; class?: string } = $props();

	const LOOK: Record<MountState, { icon: Component; tone: string; spin?: boolean }> = {
		pending: { icon: LoaderCircleIcon, tone: 'bg-secondary text-muted-foreground' },
		scanning: {
			icon: LoaderCircleIcon,
			tone: 'bg-primary-soft text-primary-ink',
			spin: true
		},
		ready: { icon: CircleCheckIcon, tone: 'bg-success-soft text-success' },
		offline: { icon: UnplugIcon, tone: 'bg-destructive-soft text-destructive' },
		suspect_empty: { icon: TriangleAlertIcon, tone: 'bg-warning-soft text-warning' },
		error: { icon: CircleAlertIcon, tone: 'bg-destructive-soft text-destructive' }
	};
	const look = $derived(LOOK[state]);
</script>

<span
	class={cn(
		'inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-sm font-semibold whitespace-nowrap',
		look.tone,
		className
	)}
>
	<look.icon
		class={cn('size-3.5 shrink-0', look.spin && 'animate-spin motion-reduce:animate-none')}
		aria-hidden="true"
	/>
	{STATE_TEXT[state]()}
</span>
