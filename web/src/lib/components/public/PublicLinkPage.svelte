<script lang="ts">
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import DownloadIcon from '@lucide/svelte/icons/download';
	import LinkOffIcon from '@lucide/svelte/icons/link-2-off';
	import LockIcon from '@lucide/svelte/icons/lock';
	import PackageIcon from '@lucide/svelte/icons/package';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import { tick } from 'svelte';
	import { SvelteSet } from 'svelte/reactivity';
	import { api, ApiError } from '#lib/api/index.ts';
	import type { PublicChildren, PublicItem, PublicLink } from '#lib/api/types.ts';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { kindOf } from '#lib/files/model.ts';
	import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import PublicPreview from './PublicPreview.svelte';

	/*
	 * The visitor's page of a share or drop link (v0.5, #245, #246). It stands
	 * apart from the app: no sidebar, no session, only the public routes of
	 * the link. Every link that does not work shows the same neutral text,
	 * whatever the reason (expired, disabled, item in the trash, limit
	 * reached): the page never says which, nor whether the link ever existed.
	 */
	let { token }: { token: string } = $props();

	const locale = getLocale();

	type Status = 'loading' | 'ready' | 'password' | 'unavailable' | 'error';
	let status = $state<Status>('loading');
	let link = $state<PublicLink | null>(null);
	let listing = $state<PublicChildren | null>(null);
	let listingStatus = $state<'loading' | 'ready' | 'error'>('loading');
	let previewing = $state<PublicItem | null>(null);
	/** Thumbnails that did not load: their icon shows instead. */
	const noThumb = new SvelteSet<string>();

	let password = $state('');
	let passwordError = $state<string | null>(null);
	let checking = $state(false);
	let passwordField = $state<HTMLInputElement | null>(null);

	/** What a failed call means for the page: the neutral page, the password form, or a retry. */
	function settle(error: unknown): Status {
		if (error instanceof ApiError) {
			if (error.code === 'link_password_required') return 'password';
			if (error.status === 404 || error.code === 'link_unavailable') return 'unavailable';
		}
		return 'error';
	}

	async function load() {
		status = 'loading';
		try {
			link = await api.publicLink(token);
			if (link.passwordRequired) {
				status = 'password';
				await tick();
				passwordField?.focus();
				return;
			}
			status = 'ready';
			if (link.kind === 'share' && link.item.isDir) await openFolder();
		} catch (error) {
			status = settle(error);
		}
	}

	$effect(() => {
		void token;
		void load();
	});

	/*
	 * A download is a plain link: when the limit of downloads was reached while
	 * the page was open, the browser gets a 404 and shows nothing. So one click
	 * on a download (file or zip, here or in the preview) reads the link once
	 * more, a moment later, and swaps in the neutral page if it is over.
	 * No call is made while nobody downloads.
	 */
	const RECHECK_MS = 1500;
	let recheck: ReturnType<typeof setTimeout> | undefined;

	function downloaded(event: MouseEvent) {
		if (!(event.target instanceof Element) || !event.target.closest('a[download]')) return;
		if (status !== 'ready') return;
		clearTimeout(recheck);
		recheck = setTimeout(async () => {
			try {
				await api.publicLink(token);
			} catch (error) {
				if (settle(error) !== 'unavailable') return;
				previewing = null;
				status = 'unavailable';
			}
		}, RECHECK_MS);
	}

	$effect(() => () => clearTimeout(recheck));

	async function openFolder(id?: string) {
		listingStatus = 'loading';
		try {
			listing = await api.publicChildren(token, id);
			listingStatus = 'ready';
		} catch (error) {
			const next = settle(error);
			if (next === 'error') listingStatus = 'error';
			else status = next;
		}
	}

	async function unlock(event: SubmitEvent) {
		event.preventDefault();
		if (checking || password === '') return;
		checking = true;
		passwordError = null;
		try {
			await api.publicLinkPassword(token, password);
			password = '';
			await load();
		} catch (error) {
			if (error instanceof ApiError && error.code === 'link_password_wrong') {
				passwordError = m.public_password_wrong();
			} else if (error instanceof ApiError && error.status === 429) {
				passwordError = m.public_password_limited();
			} else if (error instanceof ApiError && error.status === 404) {
				status = 'unavailable';
			} else passwordError = m.err_generic();
			await tick();
			passwordField?.focus();
		} finally {
			checking = false;
		}
	}

	const sizeOf = (item: PublicItem) => formatBytes(item.size, locale);
	const kindFor = (item: PublicItem) => (item.isDir ? 'folder' : kindOf(item.name, item.mime));
	/** At the shared folder itself the zip is the whole share; below it, the folder shown. */
	const zipFolder = $derived(listing && listing.path.length > 1 ? listing.folder.id : undefined);
	const downloadsLimited = $derived(
		link !== null && !link.passwordRequired && link.kind === 'share' && link.downloadsLimited
	);
	const sharedItem = $derived(
		link && !link.passwordRequired && link.kind === 'share' ? link.item : null
	);
</script>

<!-- The preview dialog is outside the page's tree, so one listener on the document sees every download. -->
<svelte:document onclick={downloaded} />

<svelte:head>
	<title>{sharedItem ? `${sharedItem.name} · Orrby` : 'Orrby'}</title>
	<meta name="robots" content="noindex, nofollow" />
	<meta name="referrer" content="no-referrer" />
</svelte:head>

{#snippet thumb(item: PublicItem)}
	{#if item.thumbnail === 'ready' && !noThumb.has(item.id)}
		<img
			src={api.publicThumbnailUrl(token, item.id, 256)}
			alt=""
			loading="lazy"
			class="size-10 shrink-0 rounded-md object-cover"
			onerror={() => noThumb.add(item.id)}
		/>
	{:else}
		<FileIcon kind={kindFor(item)} class="size-10" />
	{/if}
{/snippet}

<div class="min-h-dvh bg-background">
	<header class="mx-auto flex w-full max-w-3xl items-center gap-2.5 px-4 pt-6 pb-4">
		<svg class="size-[26px] shrink-0 text-primary" viewBox="0 0 24 24" aria-hidden="true">
			<circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" stroke-width="2" />
			<circle cx="12" cy="12" r="4" fill="currentColor" />
		</svg>
		<span class="text-xl font-bold tracking-tight">Orrby</span>
	</header>

	<main class="mx-auto w-full max-w-3xl px-4 pb-12">
		{#if status === 'loading'}
			<div class="grid gap-3" aria-busy="true" aria-label={m.state_loading()}>
				<Skeleton class="h-16 w-full" />
				<Skeleton class="h-48 w-full" />
			</div>
		{:else if status === 'unavailable'}
			<div
				role="status"
				class="flex flex-col items-center gap-3 rounded-lg border border-border bg-card px-6 py-14 text-center"
				data-testid="public-unavailable"
			>
				<span
					class="grid size-14 place-items-center rounded-full bg-secondary text-muted-foreground"
				>
					<LinkOffIcon class="size-6" aria-hidden="true" />
				</span>
				<h1 class="text-xl font-bold">{m.public_unavailable_title()}</h1>
				<p class="max-w-md text-muted-foreground">{m.public_unavailable_text()}</p>
			</div>
		{:else if status === 'error'}
			<div
				role="alert"
				class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong bg-card p-4"
			>
				<p class="flex-1">{m.public_error()}</p>
				<Button variant="secondary" onclick={load}>
					<RotateCcwIcon aria-hidden="true" />
					{m.action_retry()}
				</Button>
			</div>
		{:else if status === 'password'}
			<form
				class="mx-auto grid max-w-sm gap-4 rounded-lg border border-border bg-card p-5 shadow-raised sm:p-6"
				onsubmit={unlock}
				data-testid="public-password"
			>
				<div class="flex items-center gap-3">
					<span
						class="grid size-10 place-items-center rounded-md bg-primary-soft text-primary-ink"
					>
						<LockIcon class="size-5" aria-hidden="true" />
					</span>
					<h1 class="text-lg font-bold">{m.public_password_title()}</h1>
				</div>
				<p class="text-muted-foreground">{m.public_password_text()}</p>
				<div class="grid gap-1.5">
					<label for="public-password" class="text-sm font-semibold">
						{m.public_password_label()}
					</label>
					<Input
						id="public-password"
						type="password"
						autocomplete="off"
						bind:value={password}
						bind:ref={passwordField}
						aria-invalid={passwordError ? true : undefined}
						aria-describedby={passwordError ? 'public-password-error' : undefined}
					/>
					{#if passwordError}
						<p id="public-password-error" role="alert" class="text-sm text-destructive">
							{passwordError}
						</p>
					{/if}
				</div>
				<Button type="submit" disabled={checking || password === ''}>
					{m.public_password_open()}
				</Button>
			</form>
		{:else if link && !link.passwordRequired && link.kind === 'drop'}
			<!-- Its code (and the tus client it fetches) stays out of a visitor who only reads. -->
			{#await import('./PublicDropPage.svelte')}
				<div class="grid gap-3" aria-busy="true" aria-label={m.state_loading()}>
					<Skeleton class="h-16 w-full" />
					<Skeleton class="h-48 w-full" />
				</div>
			{:then { default: DropPage }}
				<DropPage
					{token}
					folderName={link.folderName}
					maxFileBytes={link.maxFileBytes}
					filesLeft={link.filesLeft}
				/>
			{:catch}
				<div
					role="alert"
					class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong bg-card p-4"
				>
					<p class="flex-1">{m.public_error()}</p>
					<Button variant="secondary" onclick={load}>
						<RotateCcwIcon aria-hidden="true" />
						{m.action_retry()}
					</Button>
				</div>
			{/await}
		{:else if sharedItem && !sharedItem.isDir}
			<section aria-labelledby="public-title" class="grid gap-4">
				<div
					class="flex flex-wrap items-center gap-4 rounded-lg border border-border bg-card p-4"
				>
					<FileIcon kind={kindFor(sharedItem)} class="size-12" iconClass="size-6" />
					<div class="min-w-0 flex-1">
						<h1 id="public-title" class="text-lg font-bold [overflow-wrap:anywhere]">
							{sharedItem.name}
						</h1>
						<p class="text-sm text-muted-foreground">
							{sizeOf(sharedItem)}
							{#if link && !link.passwordRequired && link.kind === 'share' && link.expiresAt}
								· {m.public_valid_until({
									date: formatExactDate(new Date(link.expiresAt), locale)
								})}
							{/if}
						</p>
					</div>
					<Button href={api.publicDownloadUrl(token)} download class="max-sm:w-full">
						<DownloadIcon aria-hidden="true" />
						{m.action_download()}
					</Button>
				</div>
				<PublicPreview {token} item={sharedItem} limited={downloadsLimited} />
			</section>
		{:else if sharedItem}
			<section aria-labelledby="public-title" class="grid gap-4">
				<div
					class="flex flex-wrap items-center gap-4 rounded-lg border border-border bg-card p-4"
				>
					<FileIcon kind="folder" class="size-12" iconClass="size-6" />
					<div class="min-w-0 flex-1">
						<h1 id="public-title" class="text-lg font-bold [overflow-wrap:anywhere]">
							{sharedItem.name}
						</h1>
						{#if link && !link.passwordRequired && link.kind === 'share' && link.expiresAt}
							<p class="text-sm text-muted-foreground">
								{m.public_valid_until({
									date: formatExactDate(new Date(link.expiresAt), locale)
								})}
							</p>
						{/if}
					</div>
					<Button
						href={api.publicZipUrl(token, zipFolder)}
						download
						class="max-sm:w-full"
					>
						<PackageIcon aria-hidden="true" />
						{m.public_download_zip()}
					</Button>
				</div>

				{#if listing && listing.path.length > 1}
					<nav aria-label={m.public_path_label()} class="min-w-0">
						<ol
							class="flex flex-wrap items-center gap-0.5 text-sm text-muted-foreground"
						>
							{#each listing.path as crumb, index (crumb.id)}
								{const last = $derived(index === listing.path.length - 1)}
								<li class="flex items-center gap-0.5">
									{#if last}
										<span
											class="px-1.5 py-1 font-semibold text-foreground"
											aria-current="location"
										>
											{crumb.name}
										</span>
									{:else}
										<button
											type="button"
											class="cursor-pointer rounded-md px-1.5 py-1 font-medium hover:bg-accent hover:text-foreground pointer-coarse:min-h-11"
											onclick={() =>
												void openFolder(index === 0 ? undefined : crumb.id)}
										>
											{crumb.name}
										</button>
										<ChevronRightIcon class="size-3.5" aria-hidden="true" />
									{/if}
								</li>
							{/each}
						</ol>
					</nav>
				{/if}

				{#if listingStatus === 'loading' && !listing}
					<div class="grid gap-2" aria-busy="true" aria-label={m.state_loading()}>
						{#each [0, 1, 2] as row (row)}
							<Skeleton class="h-14 w-full" />
						{/each}
					</div>
				{:else if listingStatus === 'error'}
					<div
						role="alert"
						class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong bg-card p-4"
					>
						<p class="flex-1">{m.public_error()}</p>
						<Button
							variant="secondary"
							onclick={() => void openFolder(listing?.folder.id)}
						>
							<RotateCcwIcon aria-hidden="true" />
							{m.action_retry()}
						</Button>
					</div>
				{:else if listing && listing.items.length === 0}
					<p
						role="status"
						class="rounded-lg border border-border bg-card px-4 py-10 text-center text-muted-foreground"
					>
						{m.public_folder_empty()}
					</p>
				{:else if listing}
					<ul
						class="grid overflow-hidden rounded-lg border border-border bg-card"
						aria-label={m.public_list_label()}
						aria-busy={listingStatus === 'loading'}
					>
						{#each listing.items as item (item.id)}
							<li
								class="flex items-center gap-3 border-b border-border px-3 py-2 last:border-b-0"
							>
								{@render thumb(item)}
								<button
									type="button"
									class="flex min-h-10 min-w-0 flex-1 cursor-pointer flex-col items-start rounded-md text-start outline-none focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:min-h-11"
									onclick={() =>
										item.isDir ? void openFolder(item.id) : (previewing = item)}
								>
									<span class="max-w-full truncate font-semibold">
										{item.name}
									</span>
									<span class="text-sm text-muted-foreground">
										{item.isDir ? '' : `${sizeOf(item)} · `}{formatExactDate(
											new Date(item.modifiedAt),
											locale
										)}
									</span>
								</button>
								{#if !item.isDir}
									<!-- A file of the API, not a page of the app: no resolve(). -->
									<!-- eslint-disable svelte/no-navigation-without-resolve -->
									<a
										href={api.publicDownloadUrl(token, item.id)}
										download
										aria-label={m.public_download_file({ name: item.name })}
										class="grid size-9 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/40 focus-visible:outline-none pointer-coarse:size-11"
									>
										<DownloadIcon class="size-4.5" aria-hidden="true" />
									</a>
									<!-- eslint-enable svelte/no-navigation-without-resolve -->
								{/if}
							</li>
						{/each}
					</ul>
					{#if listing.truncated}
						<p class="text-sm text-muted-foreground" role="status">
							{m.public_list_truncated()}
						</p>
					{/if}
				{/if}
			</section>
		{/if}
	</main>
</div>

<Dialog.Root bind:open={() => previewing !== null, (open) => !open && (previewing = null)}>
	<Dialog.Content class="max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-3xl">
		{#if previewing}
			<Dialog.Header>
				<Dialog.Title class="[overflow-wrap:anywhere]">{previewing.name}</Dialog.Title>
				<Dialog.Description>{sizeOf(previewing)}</Dialog.Description>
			</Dialog.Header>
			<PublicPreview
				{token}
				item={previewing}
				node={previewing.id}
				limited={downloadsLimited}
			/>
			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
					{m.action_close()}
				</Dialog.Close>
				<Button href={api.publicDownloadUrl(token, previewing.id)} download>
					<DownloadIcon aria-hidden="true" />
					{m.action_download()}
				</Button>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>
