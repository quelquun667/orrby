<script lang="ts">
	import type { Snippet } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { goto, invalidateAll } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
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
	import { menuEntryAt } from '#lib/addons/registry.ts';
	// Registers the confirmation window with the client: a sensitive action refused for a stale sign-in asks it.
	import { watchConfirmReturn } from '#lib/auth/confirm.svelte.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import LeaveGuard from '#lib/forms/LeaveGuard.svelte';
	import * as Sheet from '#lib/components/ui/sheet/index.ts';
	import { pickFiles, startCreateFolder, startRename, trashMany } from '#lib/files/actions.ts';
	import { clipboard } from '#lib/files/clipboard.svelte.ts';
	import {
		copyToClipboard,
		cutToClipboard,
		handlePaste,
		watchCopyTasks,
		writeNamesTo
	} from '#lib/files/copy.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import { explorerHost } from '#lib/files/explorer-host.svelte.ts';
	import { EXPLORER_ROUTES, folderHref, spaceHref } from '#lib/files/nav.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import { watchUploads } from '#lib/files/usage.ts';
	import {
		err_drop_folder,
		explorer_reload_failed,
		nav_admin,
		nav_home,
		nav_main_label,
		nav_storage,
		nav_trash
	} from '#lib/paraglide/messages.js';
	import {
		arrowTarget,
		gridColumns,
		inFileArea,
		inOverlay,
		isTyping,
		shortcutApplies,
		shortcutFor
	} from '#lib/shell/keys.ts';
	import { activity } from '#lib/tasks/activity.svelte.ts';
	import { connection } from '#lib/shell/online.svelte.ts';
	import { staleVersion } from '#lib/shell/stale.svelte.ts';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { isScanning } from '#lib/storage/mounts.ts';
	import { uploadQueue } from '#lib/upload/index.ts';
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

	// Something new arrived in a folder: show it if that folder is on screen, and look at the
	// bytes used again (the storage gauge). A burst of finished files makes one of each.
	$effect(() => watchUploads(uploadQueue, explorer, spaces));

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

	// A dropped folder with no file in it has no row in the panel to carry its failure.
	$effect(() => uploadQueue.onFolderFailed(() => toast.error(err_drop_folder())));

	// What Copy and Cut held goes with the session: the shell is left when it ends.
	$effect(() => () => clipboard.clear());

	// A large copy that ended shows its items in the folder it went to.
	$effect(() => watchCopyTasks(activity.tasks));

	// The network going away and coming back is told in a band under the top bar.
	$effect(() => connection.start(window));

	// A tab that outlived an update cannot fetch its late parts: say so, with a Reload button.
	$effect(() => staleVersion.listen(window));

	/** True while a modal dialog (or the phone drawer) is open: shortcuts then belong to it. */
	function modalOpen(): boolean {
		return (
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

	/**
	 * Opens the menu of the row that has the focus, else the menu of the empty
	 * list, as a right click would (the Menu key, Shift+F10). The list's own
	 * triggers take the `contextmenu` event: the key does not open a second one.
	 */
	function openMenuByKey(event: KeyboardEvent): void {
		const row = document.activeElement?.closest<HTMLElement>('[data-file-row]') ?? null;
		const anchor = row ?? document.querySelector<HTMLElement>('[data-file-list]');
		if (!anchor) return;
		event.preventDefault();
		const rect = anchor.getBoundingClientRect();
		anchor.dispatchEvent(
			new MouseEvent('contextmenu', {
				bubbles: true,
				cancelable: true,
				button: 2,
				clientX: rect.left + (row ? Math.min(24, rect.width / 2) : 8),
				clientY: rect.top + (row ? rect.height / 2 : 8)
			})
		);
	}

	/** The browser's copy, cut and paste events: only on the explorer, in the file area, outside fields, menus and dialogs. */
	function clipboardApplies(event: ClipboardEvent, text: boolean): boolean {
		return (
			onExplorer &&
			!modalOpen() &&
			!isTyping(event.target) &&
			!inOverlay(event.target as HTMLElement | null) &&
			inFileArea(event.target as HTMLElement | null) &&
			!(text && textSelected())
		);
	}

	/** Copy and cut by the browser (its menu, or the key): the names go to the computer's clipboard with the event. */
	function onclipboardout(event: ClipboardEvent, cut: boolean): void {
		if (!clipboardApplies(event, true) || files.targets.length === 0) return;
		if (cut) {
			if (!explorer.mayChange) return;
			clipboard.cut(files.targets);
		} else clipboard.copy(files.targets);
		writeNamesTo(event, files.targets);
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
			} else if (files.selectedId === null && clipboard.mode === 'cut' && !clipboard.isEmpty) {
				// Nothing picked: Escape gives up the cut.
				event.preventDefault();
				clipboard.clear();
			}
		} else if (shortcut === 'copy') {
			// No preventDefault: the browser's copy event follows and writes the names too.
			copyToClipboard(files.targets);
		} else if (shortcut === 'cut') {
			if (!explorer.mayChange) return;
			cutToClipboard(files.targets);
		} else if (shortcut === 'menu') {
			openMenuByKey(event);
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
</script>

<svelte:window
	{onkeydown}
	oncopy={(event) => onclipboardout(event, false)}
	oncut={(event) => onclipboardout(event, true)}
	onpaste={(event) => {
		if (clipboardApplies(event, false)) handlePaste(event);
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
		{#if shell.isPhone}
			<PhoneTopBar title={onExplorer ? undefined : pageTitle} home={onHome} />
		{:else if onExplorer || onHome}
			<DesktopTopBar home={onHome} />
		{/if}
		<OfflineBanner />
		<StaleBanner />
		<PasswordNotice />
		<main class="flex min-h-0 flex-1">
			<!-- One explorer for all its routes, handed over by their chunks: from a folder to another, or back, the page stays and only its rows change (#199). Nothing until an explorer route was loaded; it draws nothing on the other routes. -->
			<explorerHost.page />
			{@render children()}
		</main>
	</div>
</div>

{#if shell.isPhone}
	<Sheet.Root bind:open={shell.drawerOpen}>
		<Sheet.Content side="left" class="px-0">
			<Sheet.Title class="sr-only">{nav_main_label()}</Sheet.Title>
			<Sheet.Description class="sr-only">{nav_main_label()}</Sheet.Description>
			<Sidebar drawer onnavigate={() => (shell.drawerOpen = false)} />
		</Sheet.Content>
	</Sheet.Root>
{/if}

<!-- Hidden while the time bar is open: it would sit over the day chips, and the past writes nothing. -->
{#if shell.isPhone && onExplorer && explorer.mayUpload && !timeMachine.open}
	<AddMenu />
{/if}

<!-- Not needed for the first screen: fetched once it is drawn (see Deferred). -->
<Deferred load={() => import('#lib/components/app/NameDialog.svelte')} />
<Deferred load={() => import('#lib/components/app/ShortcutsDialog.svelte')} />
<!-- The palette is fetched when it is first opened, not before (see PaletteHost). -->
<PaletteHost />
<Deferred load={() => import('#lib/components/app/ConflictDialog.svelte')} />
<Deferred load={() => import('#lib/components/app/MoveDialog.svelte')} />
<Deferred load={() => import('#lib/components/sharing/ShareDialog.svelte')} />
<Deferred load={() => import('#lib/components/access/PermissionsDialog.svelte')} />
<Deferred load={() => import('#lib/components/upload/UploadPanel.svelte')} />
<Deferred load={() => import('#lib/components/preview/Viewer.svelte')} />
<!-- What the added addons keep on every page (Devices: its connection and the files it receives). -->
<AddonParts slot="host" />
<LeaveGuard />
<!-- The window of the confirmed mode (#329): fetched with the other dialogs, opened by the client. -->
<Deferred load={() => import('#lib/components/app/ReauthDialog.svelte')} />
