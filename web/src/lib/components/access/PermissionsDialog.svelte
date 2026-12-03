<script lang="ts">
	import { api } from '#lib/api/index.ts';
	import { ApiError } from '#lib/api/client.ts';
	import type {
		AccessLevel,
		EffectiveAccess,
		EntryLevel,
		NodeAccess,
		NodeAccessManaged,
		Principal
	} from '#lib/api/types.ts';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { permissions } from './state.svelte.ts';

	/*
	 * The Permissions window of an item (#273): its own entries, what it
	 * inherits, the inheritance that can be cut, the hidden flag, and a
	 * person's effective access. Nothing is sent before "Save" (owner's
	 * decision, PLAN §8.4); closing with changes asks Save / Leave / Stay.
	 * Below full control the server gives only the caller's own level, and
	 * the window shows just that. An entry is never at "No access": it would
	 * take nothing away (rights add up); cutting the inheritance does.
	 */
	const levels: AccessLevel[] = ['drop', 'read', 'write', 'full'];
	const levelName: Record<EntryLevel, () => string> = {
		none: m.access_level_none,
		drop: m.access_level_drop,
		read: m.access_level_read,
		write: m.access_level_write,
		full: m.access_level_full
	};

	let loaded = $state<NodeAccess | null>(null);
	let inherit = $state(true);
	let hidden = $state(false);
	let entries = $state<{ principal: Principal; level: AccessLevel }[]>([]);
	let onCut = $state<'copy' | 'empty' | null>(null);
	let error = $state<string | null>(null);
	let cutError = $state(false);
	let saving = $state(false);
	let leaving = $state(false);
	let query = $state('');
	let found = $state<Principal[]>([]);
	let explained = $state<EffectiveAccess | null>(null);
	let explainFor = $state<Principal | null>(null);
	let firstControl = $state<HTMLElement | null>(null);

	const open = $derived(permissions.entry !== null);
	const managed = $derived(loaded?.canChange ? (loaded as NodeAccessManaged) : null);
	const dirty = $derived(
		managed !== null &&
			(inherit !== managed.inherit ||
				hidden !== managed.hidden ||
				JSON.stringify(entries.map((e) => [e.principal.kind, e.principal.id, e.level])) !==
					JSON.stringify(
						managed.entries.map((e) => [e.principal.kind, e.principal.id, e.level])
					))
	);
	const cutting = $derived(managed !== null && managed.inherit && !inherit);
	const has = (p: Principal) =>
		entries.some((e) => e.principal.kind === p.kind && e.principal.id === p.id);
	const offered = $derived(found.filter((p) => !has(p)));

	$effect(() => {
		const entry = permissions.entry;
		if (!entry) return;
		reset(null);
		found = [];
		query = '';
		api.teams.access.nodeAccess(entry.id).then((a) => {
			reset(a);
			if (a.canChange) void search();
		}, fail);
	});

	// The content comes after the window opens: once it is there, the focus
	// goes to its first control (the window put it on "Close" meanwhile).
	$effect(() => {
		if (firstControl && !leaving) firstControl.focus();
	});

	function reset(a: NodeAccess | null) {
		loaded = a;
		const own = a?.canChange ? a : null;
		inherit = own?.inherit ?? true;
		hidden = own?.hidden ?? false;
		entries = own
			? own.entries
					.filter((e) => e.level !== 'none')
					.map((e) => ({ principal: e.principal, level: e.level as AccessLevel }))
			: [];
		onCut = null;
		error = null;
		cutError = false;
		leaving = false;
		explained = null;
		explainFor = null;
	}

	function fail(e: unknown) {
		error =
			e instanceof ApiError && e.status === 403
				? m.access_error_forbidden()
				: m.access_error_generic();
	}

	async function search() {
		try {
			found = (await api.teams.access.principals(query.trim())).principals;
		} catch (e) {
			fail(e);
		}
	}

	function add(p: Principal) {
		if (!has(p)) entries = [...entries, { principal: p, level: 'read' }];
	}

	async function explain(p: Principal) {
		if (!permissions.entry || p.kind !== 'user') return;
		explainFor = p;
		try {
			explained = await api.teams.access.explainAccess(permissions.entry.id, p.id);
		} catch (e) {
			fail(e);
		}
	}

	async function save(): Promise<boolean> {
		if (!permissions.entry || !managed) return false;
		if (cutting && !onCut) {
			cutError = true;
			return false;
		}
		saving = true;
		error = null;
		try {
			const next = await api.teams.access.updateNodeAccess(permissions.entry.id, {
				inherit,
				hidden,
				entries: entries.map((e) => ({
					principal: { kind: e.principal.kind, id: e.principal.id },
					level: e.level
				})),
				...(cutting && onCut ? { onCut } : {})
			});
			reset(next);
			return true;
		} catch (e) {
			fail(e);
			return false;
		} finally {
			saving = false;
		}
	}

	function close() {
		permissions.entry = null;
		reset(null);
	}

	function requestClose(next: boolean) {
		if (next) return;
		if (dirty) leaving = true;
		else close();
	}

	/** The server names a node by its own name; the item itself by the name the explorer shows. */
	function nodeName(id: string | null, name: string): string {
		return id !== null && id === permissions.entry?.id ? permissions.entry.name : name;
	}

	function sourceText(a: EffectiveAccess): string {
		switch (a.source.kind) {
			case 'entry': {
				const where = nodeName(a.source.fromNodeId, a.source.fromName);
				return a.source.principal.kind === 'group'
					? m.access_source_entry_group({ who: a.source.principal.name, where })
					: m.access_source_entry({ who: a.source.principal.name, where });
			}
			case 'owner':
				return m.access_source_owner();
			case 'admin':
				return m.access_source_admin();
			default:
				return m.access_source_none();
		}
	}
</script>

{#snippet who(p: Principal)}
	{#if p.kind === 'group'}
		<span class="flex-1 truncate">{m.access_group({ name: p.name })}</span>
	{:else}
		<button
			type="button"
			class="flex-1 truncate text-left underline underline-offset-2"
			onclick={() => explain(p)}
		>
			{p.name}
		</button>
	{/if}
{/snippet}

<Dialog.Root bind:open={() => open, requestClose}>
	<Dialog.Content class="max-h-[90vh] overflow-y-auto sm:max-w-xl">
		<Dialog.Header class="pr-8">
			<Dialog.Title class="break-words">
				{m.access_title({ name: permissions.entry?.name ?? '' })}
			</Dialog.Title>
			<Dialog.Description>
				{loaded && !managed ? m.access_mine_note() : m.access_description()}
			</Dialog.Description>
		</Dialog.Header>

		{#if leaving}
			<div role="alertdialog" aria-labelledby="access-leave" class="space-y-3">
				<p id="access-leave">{m.access_leave_question()}</p>
				{#if error || cutError}<p role="alert" class="text-sm text-destructive">
						{error ?? m.access_cut_required()}
					</p>{/if}
				<div class="flex flex-wrap justify-end gap-2">
					<Button
						type="button"
						variant="ghost"
						onclick={() => {
							leaving = false;
							error = null;
						}}
					>
						{m.access_leave_cancel()}
					</Button>
					<Button type="button" variant="secondary" onclick={close}>
						{m.access_leave_discard()}
					</Button>
					<Button
						type="button"
						disabled={saving}
						onclick={async () => (await save()) && close()}
					>
						{m.access_save()}
					</Button>
				</div>
			</div>
		{:else if !loaded}
			<p class="text-sm text-muted-foreground" role={error ? 'alert' : undefined}>
				{error ?? m.access_loading()}
			</p>
		{:else if !managed}
			<div class="space-y-2 text-sm">
				<p>{m.access_mine({ level: levelName[loaded.level]() })}</p>
			</div>
			<Dialog.Footer>
				<Dialog.Close
					type="button"
					class={buttonVariants({ variant: 'ghost' })}
					bind:ref={firstControl}
				>
					{m.access_close()}
				</Dialog.Close>
			</Dialog.Footer>
		{:else}
			<form
				class="space-y-4"
				onsubmit={(e) => {
					e.preventDefault();
					void save();
				}}
			>
				<fieldset class="space-y-2">
					<label class="flex items-center gap-2 text-sm">
						<input type="checkbox" bind:checked={inherit} bind:this={firstControl} />
						{m.access_inherit()}
					</label>
					{#if cutting}
						<div
							class="space-y-1 rounded-md bg-muted p-2 text-sm"
							role="radiogroup"
							aria-labelledby="access-cut"
						>
							<p id="access-cut">{m.access_cut_choose()}</p>
							<label class="flex items-center gap-2">
								<input
									type="radio"
									name="onCut"
									value="copy"
									bind:group={onCut}
									onchange={() => (cutError = false)}
								/>{m.access_cut_copy()}
							</label>
							<label class="flex items-center gap-2">
								<input
									type="radio"
									name="onCut"
									value="empty"
									bind:group={onCut}
									onchange={() => (cutError = false)}
								/>{m.access_cut_empty()}
							</label>
							{#if cutError}
								<p role="alert" class="text-destructive">
									{m.access_cut_required()}
								</p>
							{/if}
						</div>
					{/if}
					<label class="flex items-center gap-2 text-sm">
						<input type="checkbox" bind:checked={hidden} />
						{m.access_hidden()}
					</label>
					<p class="text-xs text-muted-foreground">{m.access_hidden_help()}</p>
					{#if managed.mounted}
						<p class="text-xs text-muted-foreground">{m.access_mounted_help()}</p>
					{/if}
				</fieldset>

				<section aria-labelledby="access-own" class="space-y-2">
					<h3 id="access-own" class="text-sm font-semibold">{m.access_own_title()}</h3>
					<p class="text-xs text-muted-foreground">{m.access_own_help()}</p>
					{#if entries.length === 0}
						<p class="text-sm text-muted-foreground">{m.access_own_empty()}</p>
					{/if}
					<ul class="space-y-1">
						{#each entries as e, i (e.principal.kind + e.principal.id)}
							<li class="flex items-center gap-2 text-sm">
								{@render who(e.principal)}
								<select
									class="rounded-md border border-input bg-transparent px-2 py-1"
									aria-label={m.access_level_of({ name: e.principal.name })}
									bind:value={e.level}
								>
									{#each levels as l (l)}<option value={l}>
											{levelName[l]()}
										</option>{/each}
								</select>
								<Button
									type="button"
									variant="ghost"
									size="sm"
									onclick={() => (entries = entries.filter((_, j) => j !== i))}
								>
									{m.access_remove()}
								</Button>
							</li>
						{/each}
					</ul>
					<div class="flex gap-2">
						<Input
							bind:value={query}
							maxlength={64}
							placeholder={m.access_add_placeholder()}
							aria-label={m.access_add_placeholder()}
							onkeydown={(e: KeyboardEvent) => {
								if (e.key === 'Enter') {
									e.preventDefault();
									void search();
								}
							}}
						/>
						<Button type="button" variant="secondary" onclick={search}>
							{m.access_add_search()}
						</Button>
					</div>
					{#if offered.length > 0}
						<ul class="flex flex-wrap gap-1" aria-label={m.access_add_placeholder()}>
							{#each offered as p (p.kind + p.id)}
								<li>
									<Button
										type="button"
										variant="secondary"
										size="sm"
										onclick={() => add(p)}
									>
										{p.kind === 'group'
											? m.access_group({ name: p.name })
											: p.name}
									</Button>
								</li>
							{/each}
						</ul>
					{:else if found.length > 0}
						<p class="text-xs text-muted-foreground">{m.access_add_none()}</p>
					{/if}
				</section>

				{#if inherit && managed.inherited.length > 0}
					<section aria-labelledby="access-inherited" class="space-y-1">
						<h3 id="access-inherited" class="text-sm font-semibold">
							{m.access_inherited_title()}
						</h3>
						<ul class="space-y-1 text-sm text-muted-foreground">
							{#each managed.inherited as e (e.principal.kind + e.principal.id + (e.fromNodeId ?? ''))}
								<li class="flex flex-wrap items-center gap-x-1">
									<span class="flex">{@render who(e.principal)}</span>
									· {levelName[e.level]()} · {m.access_inherited_from({
										name: nodeName(e.fromNodeId, e.fromName)
									})}
								</li>
							{/each}
						</ul>
					</section>
				{/if}

				{#if explained && explainFor}
					<section
						aria-labelledby="access-effective"
						class="space-y-1 rounded-md bg-muted p-3 text-sm"
						aria-live="polite"
					>
						<h3 id="access-effective" class="font-semibold">
							{m.access_effective_title({ name: explainFor.name })}
						</h3>
						<p>{m.access_effective_level({ level: levelName[explained.level]() })}</p>
						<p>{sourceText(explained)}</p>
						{#if explained.groups.length > 0}
							<p>
								{m.access_effective_groups({
									groups: explained.groups.map((g) => g.name).join(', ')
								})}
							</p>
						{/if}
						{#if explained.stopsAt}
							<p>
								{m.access_effective_stops({
									name: nodeName(explained.stopsAt.nodeId, explained.stopsAt.name)
								})}
							</p>
						{/if}
						{#if explained.hidden}
							<p>{m.access_effective_hidden()}</p>
						{/if}
					</section>
				{/if}

				{#if error}<p role="alert" class="text-sm text-destructive">{error}</p>{/if}

				<Dialog.Footer>
					<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
						{m.access_close()}
					</Dialog.Close>
					<Button type="submit" disabled={saving || !dirty}>{m.access_save()}</Button>
				</Dialog.Footer>
			</form>
		{/if}
	</Dialog.Content>
</Dialog.Root>
