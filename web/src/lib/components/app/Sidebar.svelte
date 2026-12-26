<script lang="ts">
	import ClockIcon from '@lucide/svelte/icons/clock';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
	import HouseIcon from '@lucide/svelte/icons/house';
	import LinkIcon from '@lucide/svelte/icons/link';
	import LoaderCircleIcon from '@lucide/svelte/icons/loader-circle';
	import LockIcon from '@lucide/svelte/icons/lock';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import UnplugIcon from '@lucide/svelte/icons/unplug';
	import PanelLeftCloseIcon from '@lucide/svelte/icons/panel-left-close';
	import PanelLeftOpenIcon from '@lucide/svelte/icons/panel-left-open';
	import ShieldIcon from '@lucide/svelte/icons/shield';
	import StarIcon from '@lucide/svelte/icons/star';
	import UsersIcon from '@lucide/svelte/icons/users';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import * as Tooltip from '#lib/components/ui/tooltip/index.ts';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { addonIcon } from '#lib/addons/icons.ts';
	import { badgeOf, refreshBadges } from '#lib/addons/badges.svelte.ts';
	import { menuEntries } from '#lib/addons/registry.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { spaceHref } from '#lib/files/nav.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import {
		nav_admin,
		nav_admin_update,
		nav_favorites,
		nav_home,
		nav_main_label,
		nav_my_files,
		nav_shared,
		nav_recent,
		nav_spaces,
		nav_trash,
		sidebar_collapse,
		sidebar_expand
	} from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { sidebarStatus } from '#lib/storage/mounts-status.ts';
	import { cn } from '#lib/utils.ts';
	import NavLink from './NavLink.svelte';
	import StorageGauge from './StorageGauge.svelte';
	import UserMenu from './UserMenu.svelte';

	/*
	 * The sidebar: wordmark, main links, spaces, then the admin link, the
	 * storage gauge and the user at the bottom. It is the desktop column, or
	 * the content of the phone drawer (`drawer`).
	 */
	let {
		collapsed = false,
		drawer = false,
		onnavigate
	}: { collapsed?: boolean; drawer?: boolean; onnavigate?: () => void } = $props();

	const MAIN = $derived([
		{
			href: resolve('/(app)'),
			label: nav_home(),
			icon: HouseIcon,
			current: page.route.id === '/(app)'
		},
		{
			href: resolve('/(app)/files'),
			label: nav_my_files(),
			icon: FolderIcon,
			current: page.route.id === '/(app)/files' || page.route.id === '/(app)/files/[id]'
		},
		{
			href: resolve('/(app)/recent'),
			label: nav_recent(),
			icon: ClockIcon,
			current: page.route.id === '/(app)/recent'
		},
		{
			href: resolve('/(app)/favorites'),
			label: nav_favorites(),
			icon: StarIcon,
			current: page.route.id === '/(app)/favorites'
		},
		{
			href: resolve('/(app)/shared'),
			label: nav_shared(),
			icon: LinkIcon,
			current: page.route.id === '/(app)/shared'
		},
		{
			href: resolve('/(app)/trash'),
			label: nav_trash(),
			icon: Trash2Icon,
			current: page.route.id === '/(app)/trash'
		}
	]);

	// The menu entries of the added components (GET /auth/me), after the main links.
	const ADDON_LINKS = $derived(
		menuEntries(session.addons).map((entry) => ({
			href: entry.path,
			label: entry.label,
			icon: addonIcon(entry.icon),
			badge: badgeOf(entry.addon),
			current:
				page.url.pathname === entry.path || page.url.pathname.startsWith(`${entry.path}/`)
		}))
	);

	// The counts of the entries (overdue reminders): again on each page and every minute.
	$effect(() => {
		void page.url.pathname;
		const added = session.addons;
		void refreshBadges(added);
		const every = setInterval(() => void refreshBadges(added, true), 60_000);
		return () => clearInterval(every);
	});

	const STATUS_LOOK = {
		scanning: { icon: LoaderCircleIcon, tone: 'text-primary-ink', spin: true },
		offline: { icon: UnplugIcon, tone: 'text-destructive' },
		problem: { icon: TriangleAlertIcon, tone: 'text-warning' },
		read_only: { icon: LockIcon, tone: 'text-muted-foreground' }
	} as const;

	/** What a mounted space says about itself next to its name: scanning, offline, to check, read-only. */
	function statusOf(space: Parameters<typeof sidebarStatus>[0]) {
		const status = sidebarStatus(space);
		return status ? { label: status.label, ...STATUS_LOOK[status.kind] } : undefined;
	}

	// The spaces other than "My files": shared ones and the mounted folders the person may open.
	const SPACES = $derived(
		spaces.list
			.filter((space) => space.kind !== 'personal')
			.map((space) => ({
				href: spaceHref(space),
				label: space.name,
				icon: space.kind === 'shared' ? UsersIcon : HardDriveIcon,
				status: statusOf(space),
				current:
					page.route.id === '/(app)/spaces/[id]' && page.params.id === String(space.id)
			}))
	);
</script>

<div class={cn('flex h-full flex-col px-2.5 py-3.5', drawer && 'px-3')}>
	<div class={cn('mb-4 flex items-center gap-2.5', collapsed ? 'flex-col' : 'h-9 px-2.5')}>
		<svg class="size-[22px] shrink-0 text-primary" viewBox="0 0 24 24" aria-hidden="true">
			<circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" stroke-width="2" />
			<circle cx="12" cy="12" r="4" fill="currentColor" />
		</svg>
		{#if !collapsed}
			<span class="flex-1 text-lg font-bold tracking-tight">Orrby</span>
		{/if}
		{#if !drawer}
			<Tooltip.Root>
				<Tooltip.Trigger>
					{#snippet child({ props })}
						<button
							{...props}
							type="button"
							aria-label={collapsed ? sidebar_expand() : sidebar_collapse()}
							aria-expanded={!collapsed}
							class="grid size-8 cursor-pointer place-items-center rounded-md text-muted-foreground transition-colors duration-(--duration-fast) hover:bg-accent hover:text-foreground"
							onclick={() => (shell.sidebarCollapsed = !shell.sidebarCollapsed)}
						>
							{#if collapsed}
								<PanelLeftOpenIcon class="size-[18px]" aria-hidden="true" />
							{:else}
								<PanelLeftCloseIcon class="size-[18px]" aria-hidden="true" />
							{/if}
						</button>
					{/snippet}
				</Tooltip.Trigger>
				<Tooltip.Content side="right">
					{collapsed ? sidebar_expand() : sidebar_collapse()}
				</Tooltip.Content>
			</Tooltip.Root>
		{/if}
	</div>

	<nav aria-label={nav_main_label()} class="flex flex-col gap-0.5">
		{#each MAIN as link (link.href)}
			<NavLink
				href={link.href}
				label={link.label}
				icon={link.icon}
				current={link.current}
				{collapsed}
				tall={drawer}
				onclick={onnavigate}
			/>
		{/each}
		{#each ADDON_LINKS as link (link.href)}
			<!-- The path is `/a/<addon id>...`, a page of this app that registry.ts checked. -->
			<NavLink
				href={link.href}
				label={link.label}
				icon={link.icon}
				current={link.current}
				badge={link.badge}
				{collapsed}
				tall={drawer}
				onclick={onnavigate}
			/>
		{/each}
	</nav>

	{#if SPACES.length > 0}
		<div
			class="mt-6 flex flex-col gap-0.5"
			role="group"
			aria-labelledby={collapsed ? undefined : 'nav-spaces'}
			aria-label={collapsed ? nav_spaces() : undefined}
		>
			{#if !collapsed}
				<p
					id="nav-spaces"
					class="mb-1.5 px-2.5 text-sm font-semibold text-muted-foreground"
				>
					{nav_spaces()}
				</p>
			{/if}
			{#each SPACES as link (link.href)}
				<NavLink
					href={link.href}
					label={link.label}
					icon={link.icon}
					current={link.current}
					status={link.status}
					{collapsed}
					tall={drawer}
					onclick={onnavigate}
				/>
			{/each}
		</div>
	{/if}

	<div class="mt-auto flex flex-col gap-3.5 pt-2.5">
		{#if session.user?.isAdmin}
			<NavLink
				href={resolve('/(app)/admin/users')}
				current={page.url.pathname.startsWith('/admin')}
				label={nav_admin()}
				icon={ShieldIcon}
				dot={session.update ? nav_admin_update() : undefined}
				{collapsed}
				tall={drawer}
				onclick={onnavigate}
			/>
		{/if}
		<StorageGauge {collapsed} />
		<UserMenu {collapsed} tall={drawer} />
	</div>
</div>
