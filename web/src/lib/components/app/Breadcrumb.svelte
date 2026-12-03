<script lang="ts">
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import { crumbTarget, drag, dropZone } from '#lib/files/drag.svelte.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import { folderHref, spaceHref } from '#lib/files/nav.ts';
	import { breadcrumb_label } from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * Where the folder on screen is: the space root, then each folder down to
	 * it. Every folder but the last is a link, and a place to drop a row.
	 */
	const crumbs = $derived([
		{ name: explorer.rootLabel, href: spaceHref(explorer.space) },
		...explorer.path.map((item) => ({
			name: item.name,
			href: folderHref(item.id)
		}))
	]);

	function zoneFor(index: number) {
		const spaceId = explorer.space?.id ?? 0;
		// A root closed to the person and a passage (#321) take nothing.
		const target = crumbTarget(
			spaceId,
			explorer.path,
			index - 1,
			explorer.rootLabel,
			explorer.space?.access === 'none'
		);
		const open = explorer.space !== null && !target.closed;
		return {
			key: `crumb:${index}`,
			move: explorer.mayChange && open ? target : null,
			upload: explorer.mayUpload && open ? { spaceId, parentId: target.id } : null
		};
	}
</script>

<!-- The hrefs come from resolve() in files/nav.ts. -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
<nav aria-label={breadcrumb_label()} class="min-w-0 flex-1">
	<ol class="flex items-center gap-0.5 text-muted-foreground">
		{#each crumbs as crumb, index (index)}
			{#if index < crumbs.length - 1}
				<li class="flex min-w-0 shrink-0 items-center gap-0.5">
					<a
						href={crumb.href}
						data-drop={drag.over?.key === `crumb:${index}`}
						class={cn(
							'max-w-48 truncate rounded-md px-1.5 py-1 font-medium transition-colors duration-(--duration-fast) hover:bg-accent hover:text-foreground',
							'data-[drop=true]:bg-primary-soft data-[drop=true]:text-primary-ink data-[drop=true]:ring-2 data-[drop=true]:ring-primary'
						)}
						{@attach dropZone(() => zoneFor(index))}
					>
						{crumb.name}
					</a>
					<ChevronRightIcon class="size-4 shrink-0" aria-hidden="true" />
				</li>
			{:else}
				<li
					class="min-w-0 truncate px-1.5 py-1 font-semibold text-foreground"
					aria-current="page"
				>
					{crumb.name}
				</li>
			{/if}
		{/each}
	</ol>
</nav>
<!-- eslint-enable svelte/no-navigation-without-resolve -->
