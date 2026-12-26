<script lang="ts">
	import EllipsisIcon from '@lucide/svelte/icons/ellipsis';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import { toast } from 'svelte-sonner';
	import { session } from '#lib/auth/session.svelte.ts';
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';
	import NameInputDialog from '#lib/components/sharing/NameInputDialog.svelte';
	import ShareAccessDialog from '#lib/components/sharing/ShareAccessDialog.svelte';
	import type { ShareOps } from '#lib/components/sharing/model.ts';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		MAX_COLLECTIONS,
		PALETTE,
		PALETTE_NAMES,
		colourOf,
		displayName,
		groups,
		hexOf,
		type ColumnItem
	} from './collections.ts';

	/*
	 * The column of calendars (or of lists), the same for both. Two groups: "mine"
	 * and "shared with me" (the owner's name under each). A box shows or hides a
	 * calendar at once (a choice of display, not a setting: it is the person's own
	 * and nothing is "saved"). The menu of one's own: colour, rename, share,
	 * export, delete; of a shared one: colour for me, hide. Deleting asks, and
	 * says so when others share it. Sharing is its own dialog, which sends
	 * nothing before "Save".
	 */
	export interface ColumnOps {
		create(name: string): Promise<unknown>;
		rename(id: string, name: string): Promise<unknown>;
		colour(id: string, colour: string): Promise<unknown>;
		view(id: string, input: { hidden?: boolean; colour?: string | null }): Promise<unknown>;
		remove(id: string): Promise<void>;
		exportFile(id: string): Promise<Blob>;
		shareOps(id: string): ShareOps;
	}

	let {
		kind,
		items,
		ops,
		errorText,
		onreload,
		selected = null,
		onselect,
		isAdmin = session.user?.isAdmin === true
	}: {
		kind: 'calendar' | 'list';
		items: ColumnItem[];
		ops: ColumnOps;
		/** The words for an error the column can name (ceilings, last one), or null. */
		errorText: (error: unknown) => string | null;
		/** Something changed: the screen reads itself again. */
		onreload: () => void;
		/** With `onselect`: the one the screen shows alone (null: all of them). */
		selected?: string | null;
		/** Makes a name pick the one to show (the lists of reminders); absent, a name only toggles its box. */
		onselect?: ((id: string | null) => void) | undefined;
		isAdmin?: boolean;
	} = $props();

	const T = $derived(
		kind === 'calendar'
			? {
					heading: m.calendars_mine,
					sharedHeading: m.calendars_shared,
					add: m.calendars_new,
					fallback: m.calendars_default_name,
					max: m.calendars_max,
					last: m.calendars_last,
					plain: m.calendars_delete_plain,
					sharedText: m.calendars_delete_shared
				}
			: {
					heading: m.lists_mine,
					sharedHeading: m.lists_shared,
					add: m.lists_new,
					fallback: m.lists_default_name,
					max: m.lists_max,
					last: m.lists_last,
					plain: m.lists_delete_plain,
					sharedText: m.lists_delete_shared
				}
	);
	const colourName: Record<string, () => string> = {
		teal: m.calendar_colour_teal,
		blue: m.calendar_colour_blue,
		green: m.calendar_colour_green,
		amber: m.calendar_colour_amber,
		red: m.calendar_colour_red,
		violet: m.calendar_colour_violet,
		grey: m.calendar_colour_grey
	};

	const split = $derived(groups(items));
	const full = $derived(split.mine.length >= MAX_COLLECTIONS);
	/** The only one of the person: the server refuses to delete it, so the menu does not offer it. */
	const onlyOne = $derived(split.mine.length === 1);
	const nameOf = (item: ColumnItem) => displayName(item, T.fallback());

	let creating = $state(false);
	let renaming = $state<ColumnItem | null>(null);
	let sharing = $state<ColumnItem | null>(null);
	let deleting = $state<ColumnItem | null>(null);
	let renameOpen = $state(false);
	let shareOpen = $state(false);
	let deleteOpen = $state(false);

	/** Runs a change; says why it failed, and reads again either way. */
	async function run(work: () => Promise<unknown>): Promise<boolean> {
		try {
			await work();
			onreload();
			return true;
		} catch (error) {
			toast.error(errorText(error) ?? m.calendars_action_failed());
			onreload();
			return false;
		}
	}

	async function toggle(item: ColumnItem, shown: boolean) {
		await run(() => ops.view(item.id, { hidden: !shown }));
	}

	async function pickColour(item: ColumnItem, name: string) {
		if (item.owner === null) await run(() => ops.colour(item.id, name));
		else await run(() => ops.view(item.id, { colour: name }));
	}

	async function create(name: string) {
		if (!(await run(() => ops.create(name)))) throw new Error('refused');
	}

	async function rename(name: string) {
		const item = renaming;
		if (item && !(await run(() => ops.rename(item.id, name)))) throw new Error('refused');
	}

	async function exportItem(item: ColumnItem) {
		try {
			const blob = await ops.exportFile(item.id);
			const url = URL.createObjectURL(blob);
			const link = document.createElement('a');
			link.href = url;
			link.download = `${nameOf(item)}.ics`;
			link.click();
			setTimeout(() => URL.revokeObjectURL(url), 1000);
		} catch (error) {
			toast.error(errorText(error) ?? m.calendars_export_failed());
		}
	}

	async function remove() {
		const item = deleting;
		if (item) await run(() => ops.remove(item.id));
	}
</script>

{#snippet row(item: ColumnItem)}
	{const own = $derived(item.owner === null)}
	<li class="flex items-center gap-1" data-collection={item.id}>
		<input
			id="collection-{kind}-{item.id}"
			type="checkbox"
			class="m-2.5 size-4 shrink-0"
			style="accent-color: {hexOf(colourOf(item))}"
			checked={!item.hidden}
			aria-label={m.calendars_show({ name: nameOf(item) })}
			data-colour={colourOf(item)}
			onchange={(event) => void toggle(item, event.currentTarget.checked)}
		/>
		{#if onselect}
			<button
				type="button"
				class="min-h-9 min-w-0 flex-1 rounded-md px-1 text-start hover:bg-accent pointer-coarse:min-h-11 {selected ===
				item.id
					? 'bg-primary-soft text-primary-ink'
					: ''}"
				aria-current={selected === item.id ? 'true' : undefined}
				onclick={() => onselect(item.id)}
			>
				<span class="block truncate text-sm font-medium">{nameOf(item)}</span>
				{#if item.owner}
					<span class="block truncate text-xs text-muted-foreground">
						{item.owner.name}
					</span>
				{/if}
			</button>
		{:else}
			<label
				for="collection-{kind}-{item.id}"
				class="flex min-h-9 min-w-0 flex-1 cursor-pointer items-center pointer-coarse:min-h-11"
			>
				<span class="min-w-0">
					<span class="block truncate text-sm font-medium">{nameOf(item)}</span>
					{#if item.owner}
						<span class="block truncate text-xs text-muted-foreground">
							{item.owner.name}
						</span>
					{/if}
				</span>
			</label>
		{/if}
		<DropdownMenu.Root>
			<DropdownMenu.Trigger
				aria-label={m.collection_menu({ name: nameOf(item) })}
				class={buttonVariants({ variant: 'ghost', size: 'icon' })}
			>
				<EllipsisIcon aria-hidden="true" />
			</DropdownMenu.Trigger>
			<DropdownMenu.Content align="end" class="w-56 rounded-xl p-1.5">
				<DropdownMenu.Group>
					<DropdownMenu.GroupHeading>
						{own ? m.calendars_menu_colour() : m.calendars_colour_for_me()}
					</DropdownMenu.GroupHeading>
					<DropdownMenu.RadioGroup
						value={own ? item.colour : colourOf(item)}
						onValueChange={(name) => void pickColour(item, name)}
					>
						{#each PALETTE_NAMES as name (name)}
							<DropdownMenu.RadioItem
								value={name}
								class="min-h-9 pointer-coarse:min-h-11"
							>
								<span
									class="me-2 inline-block size-3 rounded-full"
									style="background: {PALETTE[name]}"
									aria-hidden="true"
								></span>
								{colourName[name]()}
							</DropdownMenu.RadioItem>
						{/each}
					</DropdownMenu.RadioGroup>
				</DropdownMenu.Group>
				<DropdownMenu.Separator />
				{#if own}
					<DropdownMenu.Item
						class="min-h-9 pointer-coarse:min-h-11"
						onSelect={() => {
							renaming = item;
							renameOpen = true;
						}}
					>
						{m.action_rename()}
					</DropdownMenu.Item>
					<DropdownMenu.Item
						class="min-h-9 pointer-coarse:min-h-11"
						onSelect={() => {
							sharing = item;
							shareOpen = true;
						}}
					>
						{m.share_action()}
					</DropdownMenu.Item>
					{#if session.canExport}
						<DropdownMenu.Item
							class="min-h-9 pointer-coarse:min-h-11"
							onSelect={() => void exportItem(item)}
						>
							{m.addon_export_button()}
						</DropdownMenu.Item>
					{/if}
					<DropdownMenu.Item
						class="min-h-9 text-destructive pointer-coarse:min-h-11"
						disabled={onlyOne}
						aria-describedby={onlyOne
							? `collections-last-${kind}-${item.id}`
							: undefined}
						onSelect={() => {
							deleting = item;
							deleteOpen = true;
						}}
					>
						{m.calendars_menu_delete()}
					</DropdownMenu.Item>
					{#if onlyOne}
						<p
							id="collections-last-{kind}-{item.id}"
							class="px-2 pb-1 text-xs text-muted-foreground"
						>
							{T.last()}
						</p>
					{/if}
				{:else}
					<DropdownMenu.Item
						class="min-h-9 pointer-coarse:min-h-11"
						onSelect={() => void toggle(item, false)}
					>
						{m.home_block_hide()}
					</DropdownMenu.Item>
				{/if}
			</DropdownMenu.Content>
		</DropdownMenu.Root>
	</li>
{/snippet}

<div class="grid gap-4 p-3" data-slot="collections-column" data-kind={kind}>
	{#if onselect}
		<button
			type="button"
			class="min-h-9 rounded-md px-2 text-start text-sm font-medium hover:bg-accent pointer-coarse:min-h-11 {selected ===
			null
				? 'bg-primary-soft text-primary-ink'
				: ''}"
			aria-current={selected === null ? 'true' : undefined}
			onclick={() => onselect(null)}
		>
			{m.lists_all()}
		</button>
	{/if}
	<section class="grid gap-1" aria-labelledby="collections-mine-{kind}">
		<h2
			id="collections-mine-{kind}"
			class="text-xs font-semibold tracking-wide text-muted-foreground uppercase"
		>
			{T.heading()}
		</h2>
		<ul class="grid gap-0.5">
			{#each split.mine as item (item.id)}
				{@render row(item)}
			{/each}
		</ul>
		<Button
			variant="ghost"
			size="sm"
			class="justify-start"
			disabled={full}
			aria-describedby={full ? `collections-max-${kind}` : undefined}
			onclick={() => (creating = true)}
		>
			<PlusIcon aria-hidden="true" />
			{T.add()}
		</Button>
		{#if full}
			<p id="collections-max-{kind}" class="px-2 text-xs text-muted-foreground">{T.max()}</p>
		{/if}
	</section>
	{#if split.shared.length > 0}
		<section class="grid gap-1" aria-labelledby="collections-shared-{kind}">
			<h2
				id="collections-shared-{kind}"
				class="text-xs font-semibold tracking-wide text-muted-foreground uppercase"
			>
				{T.sharedHeading()}
			</h2>
			<ul class="grid gap-0.5">
				{#each split.shared as item (item.id)}
					{@render row(item)}
				{/each}
			</ul>
		</section>
	{/if}
</div>

<NameInputDialog bind:open={creating} title={T.add()} label={m.col_name()} onsubmit={create} />
<NameInputDialog
	bind:open={renameOpen}
	title={m.calendars_rename_title({ name: renaming ? nameOf(renaming) : '' })}
	label={m.col_name()}
	initial={renaming?.name ?? ''}
	onsubmit={rename}
/>
{#if sharing}
	<ShareAccessDialog
		bind:open={shareOpen}
		name={nameOf(sharing)}
		ops={ops.shareOps(sharing.id)}
		{isAdmin}
		onsaved={onreload}
	/>
{/if}
{#if deleting}
	<ConfirmDialog
		bind:open={deleteOpen}
		title={m.collection_delete_title({ name: nameOf(deleting) })}
		description={deleting.shared > 0
			? T.sharedText({ name: nameOf(deleting), count: deleting.shared })
			: T.plain()}
		confirmLabel={m.calendars_menu_delete()}
		onconfirm={remove}
	/>
{/if}
