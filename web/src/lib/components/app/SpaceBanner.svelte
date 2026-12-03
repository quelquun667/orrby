<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import InfoIcon from '@lucide/svelte/icons/info';
	import LockIcon from '@lucide/svelte/icons/lock';
	import LoaderCircleIcon from '@lucide/svelte/icons/loader-circle';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import UnplugIcon from '@lucide/svelte/icons/unplug';
	import type { Component } from 'svelte';
	import { resolve } from '$app/paths';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import { spaceQuotaNotice } from '#lib/files/space-quota.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * What a mounted space needs to say above its list: the scan in progress
	 * (with how many files so far; the total is not known), a folder that is
	 * gone, an empty folder waiting for an administrator, a failed scan, and
	 * why nothing can be changed, and a team space near, at or over its quota
	 * (#298). The reason is the text of the banner, which
	 * the disabled buttons point to (`id="space-banner"`).
	 */
	const space = $derived(explorer.space);
	const scan = $derived(space?.kind === 'mounted' ? space.scan : undefined);
	const isAdmin = $derived(session.user?.isAdmin === true);

	type Block = {
		tone: 'info' | 'warning' | 'problem';
		icon: Component<{ class?: string; 'aria-hidden'?: 'true' }>;
		spin?: boolean;
		title: string;
		text: string;
		more?: string;
		bar?: boolean;
		link?: boolean;
	};

	const primary = $derived.by((): Block | null => {
		if (!scan) return null;
		if (scan.state === 'offline') {
			return {
				tone: 'problem',
				icon: UnplugIcon,
				title: m.mount_banner_offline_title(),
				text: m.mount_banner_offline_text(),
				more: isAdmin ? undefined : m.mount_banner_offline_member(),
				link: isAdmin
			};
		}
		if (scan.state === 'suspect_empty') {
			return {
				tone: 'warning',
				icon: TriangleAlertIcon,
				title: m.mount_banner_empty_title(),
				text: m.mount_banner_empty_text(),
				link: isAdmin
			};
		}
		if (scan.state === 'error') {
			return {
				tone: 'problem',
				icon: CircleAlertIcon,
				title: m.mount_banner_error_title(),
				text: m.mount_banner_error_text(),
				link: isAdmin
			};
		}
		if (scan.state === 'scanning' || scan.state === 'pending') {
			return {
				tone: 'info',
				icon: LoaderCircleIcon,
				spin: true,
				title: m.mount_banner_scanning_title(),
				text: m.mount_banner_scanning_text({ files: m.mount_files({ count: scan.files }) }),
				bar: true
			};
		}
		return null;
	});

	// Read-only is a state of its own, shown beside the others (offline says it all).
	const readOnly = $derived(
		space?.kind === 'mounted' && space.readOnly && scan?.state !== 'offline'
	);
	// A writable space says where its trash is, once, in small print.
	const trashNote = $derived(space?.kind === 'mounted' && !space.readOnly && explorer.mayChange);
	// The root of a space closed to the person, listed for a folder below it
	// that is open to them (#321): it shows only the way to their folders.
	const passageNote = $derived(space !== null && explorer.access === 'none' && !explorer.folder);

	// A team space close to its quota, full (new files refused) or over it (they go on).
	const quota = $derived.by(() => {
		const notice = spaceQuotaNotice(space);
		if (!notice) return null;
		const locale = getLocale();
		const figures = notice.figures && {
			used: formatBytes(notice.figures.used, locale),
			limit: formatBytes(notice.figures.limit, locale)
		};
		// Near the threshold is news, not an emergency: a polite status. At
		// the limit, or over it, an alert.
		if (notice.state === 'full') {
			return { tone: 'problem' as const, role: 'alert', text: m.space_quota_full() };
		}
		if (notice.state === 'over') {
			const text = figures ? m.space_quota_over(figures) : m.space_quota_over_short();
			return { tone: 'warning' as const, role: 'alert', text };
		}
		const text = figures ? m.space_quota_alert(figures) : m.space_quota_alert_short();
		return { tone: 'warning' as const, role: 'status', text };
	});

	const TONES = {
		info: 'border-border-strong bg-primary-soft',
		warning: 'border-warning bg-warning-soft',
		problem: 'border-destructive bg-destructive-soft'
	};
	const ICON_TONES = {
		info: 'text-primary-ink',
		warning: 'text-warning',
		problem: 'text-destructive'
	};
</script>

{#if primary || quota || readOnly || trashNote || passageNote}
	<div id="space-banner" class="mb-3 flex flex-col gap-2 md:px-2.5">
		{#if primary}
			<div
				role={primary.tone === 'info' ? 'status' : 'alert'}
				class={cn('flex gap-3 rounded-lg border p-3', TONES[primary.tone])}
			>
				<primary.icon
					class={cn(
						'mt-0.5 size-5 shrink-0',
						ICON_TONES[primary.tone],
						primary.spin && 'animate-spin motion-reduce:animate-none'
					)}
					aria-hidden="true"
				/>
				<div class="min-w-0 flex-1">
					<p class="font-semibold">{primary.title}</p>
					<p class="mt-0.5 text-sm">{primary.text}</p>
					{#if primary.more}
						<p class="mt-0.5 text-sm text-muted-foreground">{primary.more}</p>
					{/if}
					{#if primary.bar}
						<Progress
							class="mt-2 h-1.5 max-w-sm"
							aria-label={m.mount_banner_scanning_bar()}
						/>
					{/if}
					{#if primary.link}
						<Button
							variant="secondary"
							size="sm"
							class="mt-2 max-md:h-11"
							href={resolve('/(app)/admin/storage')}
						>
							{m.mount_banner_admin_link()}
						</Button>
					{/if}
				</div>
			</div>
		{/if}
		{#if quota}
			<div
				role={quota.role}
				data-slot="space-quota-banner"
				data-state={spaceQuotaNotice(space)?.state}
				class={cn('flex gap-3 rounded-lg border p-3', TONES[quota.tone])}
			>
				<TriangleAlertIcon
					class={cn('mt-0.5 size-5 shrink-0', ICON_TONES[quota.tone])}
					aria-hidden="true"
				/>
				<p class="min-w-0 flex-1 text-sm">{quota.text}</p>
			</div>
		{/if}
		{#if readOnly}
			<div class="flex gap-3 rounded-lg border border-border-strong bg-secondary p-3">
				<LockIcon class="mt-0.5 size-5 shrink-0 text-muted-foreground" aria-hidden="true" />
				<div class="min-w-0 flex-1">
					<p class="font-semibold">{m.mount_banner_read_only_title()}</p>
					<p class="mt-0.5 text-sm">{m.mount_banner_read_only_text()}</p>
					{#if isAdmin}
						<p class="mt-0.5 text-sm text-muted-foreground">
							{m.mount_banner_read_only_admin()}
						</p>
					{/if}
				</div>
			</div>
		{/if}
		{#if trashNote}
			<p class="flex items-start gap-2 text-sm text-muted-foreground">
				<InfoIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{m.mount_trash_note()}</span>
			</p>
		{/if}
		{#if passageNote}
			<p
				data-slot="passage-note"
				class="flex items-start gap-2 text-sm text-muted-foreground"
			>
				<InfoIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{m.space_passage_note()}</span>
			</p>
		{/if}
	</div>
{/if}
