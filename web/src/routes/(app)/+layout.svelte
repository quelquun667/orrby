<script lang="ts">
	import type { Snippet } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { afterNavigate, goto, invalidateAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { componentPageId } from '#lib/admin/component-path.ts';
	import { page } from '$app/state';
	import AddressBanner from '#lib/components/app/AddressBanner.svelte';
	import AddMenu from '#lib/components/app/AddMenu.svelte';
	import AddonParts from '#lib/components/app/AddonParts.svelte';
	import Deferred from '#lib/components/app/Deferred.svelte';
	import DesktopTopBar from '#lib/components/app/DesktopTopBar.svelte';
	import PhoneTopBar from '#lib/components/app/PhoneTopBar.svelte';
	import Sidebar from '#lib/components/app/Sidebar.svelte';
	import PaletteHost from '#lib/components/app/PaletteHost.svelte';
	import PasswordNotice from '#lib/components/app/PasswordNotice.svelte';
	import OfflineBanner from '#lib/components/app/OfflineBanner.svelte';
	import StaleBanner from '#lib/components/app/StaleBanner.svelte';
	import { watchClosedAddons } from '#lib/addons/gone.ts';
	import { fadePage } from '#lib/motion.ts';
	import { menuEntryAt } from '#lib/addons/registry.ts';
	// Registers the confirmation window with the client: a sensitive action refused for a stale sign-in asks it.
	import { watchConfirmReturn } from '#lib/auth/confirm.svelte.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import LeaveGuard from '#lib/forms/LeaveGuard.svelte';
	// The gestures, not `actions.ts` itself: it is fetched when one is used (actions-gate.ts).
	import {
		pickFiles,
		startCreateFolder,
		startRename,
		trashMany
	} from '#lib/files/actions-gate.ts';
	// Not the clipboard itself: it comes with the explorer's code (clip-host.ts).
	import { clipHost } from '#lib/files/clip-host.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import { explorerHost } from '#lib/files/explorer-host.svelte.ts';
	import { EXPLORER_ROUTES, folderHref, spaceHref } from '#lib/files/nav.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import {
		explorer_reload_failed,
		files_action_unavailable,
		nav_admin,
		nav_home,
		nav_storage,
		nav_trash
	} from '#lib/paraglide/messages.js';
	import {
		arrowTarget,
		clipboardEventApplies,
		gridColumns,
		shortcutApplies,
		shortcutFor
	} from '#lib/shell/keys.ts';
	import { connection } from '#lib/shell/online.svelte.ts';
	import { staleVersion } from '#lib/shell/stale.svelte.ts';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { isScanning } from '#lib/storage/mounts-status.ts';
	import { timeMachine } from '#lib/history/mode.svelte.ts';
	import { cn } from '#lib/utils.ts';

	/*
	 * The app shell: the sidebar (a drawer on phones), the top bar and the
	 * central sheet where the page goes. The shortcuts live here, on window.
	 */
	let { children }: { children: Snippet } = $props();

	// The top bar's breadcrumb, search and actions belong to the explorer.
	// Other pages (admin) bring their own header; phones keep the menu button.
	const onExplorer = $derived(EXPLORER_ROUTES.includes(page.route.id));
	const onHome = $derived(page.route.id === '/(app)');
	// The page of a component brings its own bar back to the components on a phone (1.13.0): no top bar above it.
	const onComponentPage = $derived(componentPageId(page.url.pathname) !== null);
	const pageTitle = $derived(
		page.route.id?.startsWith('/(app)/admin')
			? nav_admin()
			: page.route.id === '/(app)/trash'
				? nav_trash()
				: page.route.id === '/(app)/storage'
					? nav_storage()
					: page.route.id === '/(app)'
						? nav_home()
						: (menuEntryAt(session.addons, page.url.pathname)?.label ?? '')
	);

	// The spaces feed the sidebar everywhere; what a session loaded is forgotten when it ends.
	$effect(() => {
		void spaces.load().catch(() => {});
		return () => {
			spaces.reset();
			files.setEntries([]);
		};
	});

	// A mounted space that is being scanned shows more files each time: look again every few seconds.
	const SCAN_POLL_MS = 5000;
	$effect(() => {
		if (!spaces.list.some((space) => isScanning(space.scan))) return;
		const timer = setInterval(() => void spaces.refresh().catch(() => {}), SCAN_POLL_MS);
		return () => clearInterval(timer);
	});

	// A component closed to this account (or removed) while its page is open: the menu is read again, and the page is left (#78).
	$effect(() =>
		watchClosedAddons({ pathname: () => page.url.pathname, invalidate: () => invalidateAll() })
	);

	// Coming back to the tab: what was done on another device or tab shows in the gauge.
	$effect(() => {
		const onVisible = () => {
			if (!document.hidden) spaces.changed();
		};
		document.addEventListener('visibilitychange', onVisible);
		return () => document.removeEventListener('visibilitychange', onVisible);
	});

	// Back from the provider's sign-in of a confirmation (`?confirm=ok`, `identity`...): say how it went, then clean the address.
	watchConfirmReturn(() => page.url, {
		// eslint-disable-next-line svelte/no-navigation-without-resolve -- the address is the page's own, without the parameter
		navigate: (clean) => void goto(clean, { replace: true, reset: false }).catch(() => {}),
		show: (ok, text) =>
			ok ? toast.success(text, { duration: 10_000 }) : toast.error(text, { duration: 15_000 })
	});

	// A temporary password (orrby admin reset-password) must be changed first: every other page leads to the password section of Account.
	$effect(() => {
		if (session.user?.mustChangePassword !== true) return;
		const account = resolve('/(app)/account');
		if (page.url.pathname.startsWith(account)) return;
		// resolve() takes no fragment: the hash is appended to the resolved route.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(`${account}#password`);
	});

	// A refresh that fails keeps the list on screen; the person is told it may be out of date.
	$effect(() => {
		explorer.onReloadFailed = () => toast.error(explorer_reload_failed());
		return () => (explorer.onReloadFailed = () => {});
	});

	// What Copy and Cut held goes with the session: the shell is left when it ends.
	$effect(() => () => clipHost.events?.clear());

	// The network going away and coming back is told in a band under the top bar.
	$effect(() => connection.start(window));

	// A tab that outlived an update cannot fetch its late parts: say so, with a Reload button.
	$effect(() => staleVersion.listen(window));

	/**
	 * A dialog whose code cannot be fetched is given up and said so, instead of
	 * surging by itself when the retry works, long after the gesture.
	 */
	function giveUpDialog(): void {
		shell.dialog = null;
		toast.error(files_action_unavailable());
	}

	function giveUpMoving(): void {
		shell.moving = null;
		toast.error(files_action_unavailable());
	}

	/**
	 * True while a modal dialog (or the phone drawer) is open: shortcuts then
	 * belong to it. Also from the gesture that asks for the rename, new folder
	 * or move dialog until it is drawn: the keys typed meanwhile are meant for it.
	 */
	function modalOpen(): boolean {
		return (
			shell.dialog !== null ||
			shell.moving !== null ||
			document.querySelector(
				'[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"]'
			) !== null
		);
	}

	/** The arrow keys move the focus (and so the selection) from row to row. */
	function moveFocus(key: 'up' | 'down' | 'left' | 'right'): void {
		const rows = [...document.querySelectorAll<HTMLElement>('[data-file-row]')];
		const current = rows.findIndex(
			(row) =>
				row === document.activeElement ||
				(document.activeElement === document.body &&
					row.dataset.entryId === files.selectedId)
		);
		const columns = shell.view === 'grid' ? gridColumns(rows.map((row) => row.offsetTop)) : 1;
		const next = arrowTarget(key, current, rows.length, columns);
		if (next === null) return;
		rows[next].focus();
		rows[next].scrollIntoView({ block: 'nearest' });
	}

	/** Backspace: up one folder, as far as the space root. */
	function goUp(): void {
		const { path } = explorer;
		if (path.length === 0) return;
		const above = path[path.length - 2];
		// The helpers resolve the route.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(above ? folderHref(above.id) : spaceHref(explorer.space));
	}

	/** Some text is selected on the page: the browser copies it, not the files. */
	function textSelected(): boolean {
		return (window.getSelection()?.toString() ?? '') !== '';
	}

	/** The browser's copy, cut and paste events (keys.ts, `clipboardEventApplies`). */
	function clipboardApplies(event: ClipboardEvent, text: boolean): boolean {
		return clipboardEventApplies({
			onExplorer,
			modalOpen: modalOpen(),
			target: event.target as HTMLElement | null,
			textSelected: text && textSelected()
		});
	}

	/** Copy and cut by the browser (its menu, or the key): the names go to the computer's clipboard with the event. */
	function onclipboardout(event: ClipboardEvent, cut: boolean): void {
		if (clipboardApplies(event, true)) clipHost.events?.clipboardOut(event, cut);
	}

	function onkeydown(event: KeyboardEvent) {
		const shortcut = shortcutFor({
			key: event.key,
			ctrlKey: event.ctrlKey,
			metaKey: event.metaKey,
			altKey: event.altKey,
			shiftKey: event.shiftKey,
			defaultPrevented: event.defaultPrevented,
			target: event.target,
			modalOpen: modalOpen(),
			textSelected: textSelected()
		});
		if (!shortcut || !shortcutApplies(shortcut, onExplorer)) return;
		if (shortcut === 'search') {
			event.preventDefault();
			shell.openPalette();
		} else if (shortcut === 'filter') {
			// The folder filter belongs to the explorer; "/" is typed as usual elsewhere.
			event.preventDefault();
			shell.focusSearch();
		} else if (shortcut === 'help') {
			event.preventDefault();
			shell.helpOpen = true;
		} else if (shortcut === 'details') {
			event.preventDefault();
			shell.toggleDetails(files.selected !== null);
		} else if (shortcut === 'new-folder') {
			if (!explorer.mayChange) return;
			event.preventDefault();
			startCreateFolder();
		} else if (shortcut === 'upload') {
			if (!explorer.mayUpload) return;
			event.preventDefault();
			pickFiles();
		} else if (shortcut === 'select-all') {
			event.preventDefault();
			files.selectAll();
		} else if (shortcut === 'clear-selection') {
			if (files.checkedIds.size > 0) {
				event.preventDefault();
				files.clearChecked();
			} else if (files.selectedId === null && clipHost.events?.dropCut()) {
				// Nothing picked: Escape gave up the cut.
				event.preventDefault();
			}
		} else if (shortcut === 'copy') {
			// No preventDefault: the browser's copy event follows and writes the names too.
			clipHost.events?.copyKey();
		} else if (shortcut === 'cut') {
			if (!explorer.mayChange) return;
			clipHost.events?.cutKey();
		} else if (shortcut === 'parent') {
			event.preventDefault();
			goUp();
		} else if (shortcut === 'rename') {
			// The one row the shortcut acts on: a lone target (rows the search hides do not count).
			const [only, ...others] = files.targets;
			if (!explorer.mayChange || !only || others.length > 0) return;
			event.preventDefault();
			startRename(only.id);
		} else if (shortcut === 'trash') {
			if (!explorer.mayChange || files.targets.length === 0) return;
			event.preventDefault();
			void trashMany(files.targets.map((entry) => entry.id));
		} else {
			// An arrow key; Enter is handled by the row itself.
			event.preventDefault();
			moveFocus(shortcut);
		}
	}
	let pageArea: HTMLElement | undefined = $state();
	// The page area fades in after a change of page; the menu and the top bar stay (see lib/motion.ts).
	afterNavigate((navigation) => fadePage(pageArea, navigation));
</script>

<svelte:window
	{onkeydown}
	oncopy={(event) => onclipboardout(event, false)}
	oncut={(event) => onclipboardout(event, true)}
	onpaste={(event) => {
		// In the past nothing is written: files pasted there would land in the present.
		if (!timeMachine.past && clipboardApplies(event, false)) clipHost.events?.paste(event);
	}}
/>

<div class="flex h-dvh w-full overflow-hidden bg-background">
	{#if !shell.isPhone}
		<aside class={cn('shrink-0', shell.sidebarCollapsed ? 'w-16' : 'w-60')}>
			<Sidebar collapsed={shell.sidebarCollapsed} />
		</aside>
	{/if}

	<div
		class="relative flex min-w-0 flex-1 flex-col overflow-hidden bg-card md:my-2 md:me-2 md:rounded-xl md:border"
	>
		{#if shell.isPhone && !onComponentPage}
			<PhoneTopBar title={onExplorer ? undefined : pageTitle} home={onHome} />
		{:else if onExplorer || onHome}
			<DesktopTopBar home={onHome} />
		{/if}
		<OfflineBanner />
		<StaleBanner />
		<AddressBanner />
		<!-- For administrators only, and not needed for the first screen: its code and the texts of the storage move are fetched once the page is drawn (see Deferred). -->
		{#if session.user?.isAdmin === true}
			<Deferred load={() => import('#lib/components/storage/move/MoveBanner.svelte')} />
		{/if}
		<PasswordNotice />
		<main bind:this={pageArea} class="flex min-h-0 flex-1">
			<!-- One explorer for all its routes, handed over by their chunks: from a folder to another, or back, the page stays and only its rows change (#199). Nothing until an explorer route was loaded; it draws nothing on the other routes. -->
			<explorerHost.page />
			{@render children()}
		</main>
	</div>
</div>

{#if shell.isPhone}
	<!-- Phones only, and not needed for the first screen: fetched once it is drawn (see Deferred). -->
	<Deferred load={() => import('#lib/components/app/SidebarDrawer.svelte')} />
{/if}

<!-- Hidden while the time bar is open: it would sit over the day chips, and the past writes nothing. -->
{#if shell.isPhone && onExplorer && explorer.mayUpload && !timeMachine.open}
	<AddMenu />
{/if}

<!-- Not needed for the first screen: fetched once it is drawn (see Deferred). -->
<!-- The rename and move dialogs bring the file actions (the upload queue, the conflict questions): fetched when one opens. -->
<Deferred
	load={() => import('#lib/components/app/NameDialog.svelte')}
	onDemand
	now={shell.dialog !== null}
	onfail={giveUpDialog}
/>
<Deferred load={() => import('#lib/components/app/ShortcutsDialog.svelte')} />
<!-- The palette is fetched when it is first opened, not before (see PaletteHost). -->
<PaletteHost />
<Deferred load={() => import('#lib/components/app/ConflictDialog.svelte')} />
<Deferred
	load={() => import('#lib/components/app/MoveDialog.svelte')}
	onDemand
	now={shell.moving !== null}
	onfail={giveUpMoving}
/>
<Deferred load={() => import('#lib/components/sharing/ShareDialog.svelte')} />
<Deferred load={() => import('#lib/components/access/PermissionsDialog.svelte')} />
<Deferred load={() => import('#lib/components/upload/UploadPanel.svelte')} />
<!-- What the uploads bring to the screen (the folder shown, the storage gauge, a dropped empty folder): it needs the upload queue, so it comes with it. -->
<Deferred load={() => import('#lib/components/upload/UploadWatch.svelte')} />
<Deferred load={() => import('#lib/components/preview/Viewer.svelte')} />
<!-- What the added addons keep on every page (Devices: its connection and the files it receives). -->
<AddonParts slot="host" />
<LeaveGuard />
<!-- The window of the confirmed mode (#329): fetched with the other dialogs, opened by the client. -->
<Deferred load={() => import('#lib/components/app/ReauthDialog.svelte')} />
