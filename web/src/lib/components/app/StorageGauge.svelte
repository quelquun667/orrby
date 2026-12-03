<script lang="ts">
	import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
	import { page } from '$app/state';
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import { storageHref } from '#lib/storage/page-labels.ts';
	import {
		storage_link_label,
		storage_link_label_no_quota,
		storage_of,
		storage_used
	} from '#lib/paraglide/messages.js';

	/* The storage gauge of the sidebar: a link to the Storage page. */
	let { collapsed = false }: { collapsed?: boolean } = $props();

	// The personal space: its bytes (trash included) against the owner's quota.
	// Without a quota there is nothing to fill: the space used is shown, no bar.
	const space = $derived(spaces.personal);
	const quota = $derived(space?.quotaBytes ?? null);
	// A personal space always has its figure; null would mean none to show.
	const usedBytes = $derived(space?.usedBytes ?? null);
	const used = $derived(usedBytes === null ? '' : formatBytes(usedBytes, getLocale()));
	const total = $derived(quota === null ? null : formatBytes(quota, getLocale()));
	const percent = $derived(
		usedBytes !== null && quota ? Math.min(100, Math.round((usedBytes / quota) * 100)) : 0
	);
	const label = $derived(
		usedBytes === null
			? storage_used()
			: total === null
				? storage_link_label_no_quota({ used })
				: storage_link_label({ used, total })
	);
	const summary = $derived(
		usedBytes === null ? '' : total === null ? used : storage_of({ used, total })
	);
	const current = $derived(page.route.id === '/(app)/storage' ? 'page' : undefined);
</script>

<!-- storageHref resolves the address. -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
{#if !space}
	<!-- The spaces are not loaded yet: nothing to show. -->
{:else if collapsed}
	<Tooltip.Root>
		<Tooltip.Trigger>
			{#snippet child({ props })}
				<a
					{...props}
					href={storageHref()}
					aria-label={label}
					aria-current={current}
					class="grid h-10 w-full place-items-center rounded-md text-muted-foreground hover:bg-accent aria-[current=page]:bg-primary-soft aria-[current=page]:text-primary-ink"
				>
					<HardDriveIcon class="size-5" aria-hidden="true" />
				</a>
			{/snippet}
		</Tooltip.Trigger>
		<Tooltip.Content side="right">{summary}</Tooltip.Content>
	</Tooltip.Root>
{:else}
	<a
		href={storageHref()}
		aria-label={label}
		aria-current={current}
		class="-mx-2.5 block rounded-md p-2.5 text-foreground no-underline hover:bg-accent aria-[current=page]:bg-primary-soft"
	>
		<span
			class="mb-2 flex justify-between gap-2 text-sm text-muted-foreground"
			aria-hidden="true"
		>
			<span>{storage_used()}</span>
			<span>{summary}</span>
		</span>
		{#if total !== null && usedBytes !== null}
			<Progress value={percent} aria-hidden="true" class="h-1.5 bg-border-strong" />
		{/if}
	</a>
{/if}
<!-- eslint-enable svelte/no-navigation-without-resolve -->
